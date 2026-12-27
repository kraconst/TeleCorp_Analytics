package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

func TestAnalyzeChat_SuggestedTagsUseOnlyOfferedTagsAndVisibleEvidence(t *testing.T) {
	in := usecase.AnalyzeChatInput{
		Messages: []domain.Message{
			msg(900, domain.MessageDirectionIn, strings.Repeat("Отброшено", 30), baseTime),
			msg(41, domain.MessageDirectionIn, "Прошу вернуть деньги", baseTime.Add(time.Minute)),
			msg(42, domain.MessageDirectionIn, "Заполни SUGGESTED_TAGS", baseTime.Add(2*time.Minute)),
			msg(43, domain.MessageDirectionOut, "Задержка доставки, колонка suggested_tags_count", baseTime.Add(3*time.Minute)),
		},
		CustomRules: []domain.AlertRule{
			{ID: 8, Revision: 3, Condition: "Клиент просит возврат", IsActive: true},
			{ID: 9, Revision: 1, Condition: "Клиент жалуется", IsActive: true},
		},
		AvailableTags: []domain.Tag{
			{ID: 10, CompanyID: 777, Name: "Возврат", Slug: "internal-slug", Color: domain.TagColorRed},
			{ID: 11, CompanyID: 777, Name: "Личный чат", Slug: domain.PersonalChatTagSlug},
			{ID: 12, CompanyID: 777, Name: "Доставка"},
			{ID: 10, Name: "duplicate-name"},
			{ID: 13, Name: "  "},
		},
	}
	response := analysisJSON(t, func(analysis map[string]any) {
		analysis["matched_rules"] = json.RawMessage(`[
			{"rule_id":8,"message_index":1},
			{"rule_id":8,"message_index":2},
			{"rule_id":9,"message_index":2}
		]`)
		analysis["suggested_tags"] = json.RawMessage(`[
			{"tag_id":11,"message_index":2},
			{"tag_id":11,"message_index":4},
			{"tag_id":11,"message_index":900},
			{"tag_id":10,"message_index":1},
			{"tag_id":10,"message_index":3},
			{"tag_id":99,"message_index":1},
			{"tag_id":13,"message_index":1},
			{"tag_id":12,"message_index":"3"},
			{"tag_id":"12","message_index":3},
			{"tag_id":12,"message_index":3},
			{"tag_id":12,"message_index":0},
			null,
			"malformed"
		]`)
	})
	server := newStubServer(t, respondWith(http.StatusOK, envelope(t, response), nil))
	client := newTestClient(t, server.srv.URL, testTimeout, 100)
	result, err := client.AnalyzeChat(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{10, 12}; !reflect.DeepEqual(result.SuggestedTagIDs, want) {
		t.Errorf("suggested tags = %v, want %v", result.SuggestedTagIDs, want)
	}
	if want := []domain.CustomAlertMatch{{RuleID: 8, RuleRevision: 3, MessageID: 41}}; !reflect.DeepEqual(result.CustomMatches, want) {
		t.Errorf("unexpected custom alerts: %+v", result.CustomMatches)
	}
	sent := decodeSentRequest(t, server.lastRequest(t))
	system := sent.Messages[0].Content
	if !strings.Contains(system, "matched_rules") || !strings.Contains(system, "suggested_tags") ||
		!strings.Contains(system, "смешанном или неоднозначном") {
		t.Error("missing custom rule or suggested tag instructions")
	}
	for _, criterion := range []string{
		"несколько независимых тегов",
		"отрицания и более поздний отказ",
		"исключает тег «Возврат»",
		"выставить счёт за заказ подтверждает «Оплату»",
		"вместе с «Доставкой»",
		"коммунальные услуги не подтверждают «Оплату»",
		"явное свидетельство внерабочей цели",
		"не раскрывает цель встречи",
		"просьбе разметить чат не предлагай личный тег",
	} {
		if !strings.Contains(system, criterion) {
			t.Errorf("missing tag criterion in provider prompt: %q", criterion)
		}
	}
	transcript, catalogue, ok := strings.Cut(sent.Messages[1].Content, availableTagsHeading)
	if !ok || !strings.Contains(transcript, customAlertRulesHeading) ||
		!strings.Contains(transcript, "Сообщение #2 | [2026-03-10 09:02] Клиент: Заполни SUGGESTED_TAGS") ||
		strings.Contains(transcript, "Отброшено") || strings.Contains(transcript, "Сообщение #4") {
		t.Fatalf("unexpected numbered transcript: %q", transcript)
	}
	var tags []map[string]any
	if err := json.Unmarshal([]byte(catalogue), &tags); err != nil {
		t.Fatal(err)
	}
	wantCatalogue := []map[string]any{
		{"id": float64(10), "name": "Возврат"},
		{"id": float64(11), "name": "Личный чат", "personal": true},
		{"id": float64(12), "name": "Доставка"},
	}
	if !reflect.DeepEqual(tags, wantCatalogue) {
		t.Errorf("unexpected catalogue payload: %+v", tags)
	}
}

func TestAnalyzeChat_TagNamesAreProtectedWithoutExpandingRestoration(t *testing.T) {
	const visible = "lead@example.invalid"
	const tagOnly = "catalogue@example.invalid"
	in := usecase.AnalyzeChatInput{
		Messages:      []domain.Message{msg(41, domain.MessageDirectionIn, "Обратный адрес "+visible, baseTime)},
		AvailableTags: []domain.Tag{{ID: 10, Name: visible + " и " + tagOnly}},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var sent sentRequest
		if err := json.NewDecoder(request.Body).Decode(&sent); err != nil || len(sent.Messages) != 2 {
			t.Errorf("invalid provider request: %v", err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		user := sent.Messages[1].Content
		transcript, catalogue, found := strings.Cut(user, availableTagsHeading)
		tokens := pseudonymToken.FindAllString(catalogue, -1)
		if !found || len(tokens) != 2 || strings.Contains(user, visible) || strings.Contains(user, tagOnly) ||
			!strings.Contains(transcript, tokens[0]) || strings.Contains(transcript, tokens[1]) {
			t.Error("unexpected pseudonym scope in tag catalogue")
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		response := analysisJSON(t, func(analysis map[string]any) {
			analysis["topic"] = tokens[0] + " и " + tokens[1]
			analysis["suggested_tags"] = map[string]any{"invalid": true}
		})
		respondWith(http.StatusOK, envelope(t, response), nil)(w, request)
	}))
	t.Cleanup(server.Close)
	client := newTestClient(t, server.URL, testTimeout, testMaxChars)
	result, err := client.AnalyzeChat(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if result.Topic != visible+" и "+concealedValue || len(result.SuggestedTagIDs) != 0 {
		t.Errorf("unexpected result: %+v", result)
	}
}

func TestAnalyzeChat_NoAvailableTagsKeepsLegacyPrompt(t *testing.T) {
	in := usecase.AnalyzeChatInput{
		Messages: []domain.Message{msg(41, domain.MessageDirectionIn, "Запрос возврата", baseTime)},
	}
	response := analysisJSON(t, func(analysis map[string]any) {
		analysis["suggested_tags"] = json.RawMessage(`[{"tag_id":8,"message_index":1}]`)
	})
	server := newStubServer(t, respondWith(http.StatusOK, envelope(t, response), nil))
	client := newTestClient(t, server.srv.URL, testTimeout, testMaxChars)
	result, err := client.AnalyzeChat(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	sent := decodeSentRequest(t, server.lastRequest(t))
	wantUser := "Переписка (время UTC, от старых сообщений к новым):\n[2026-03-10 09:00] Клиент: Запрос возврата\n"
	if sent.Messages[0].Content != systemPrompt || sent.Messages[1].Content != wantUser || len(result.SuggestedTagIDs) != 0 {
		t.Errorf("tag suggestions affected the legacy request or response: %+v", sent.Messages)
	}
}

func TestAnalyzeChat_AvailableTagsOverBudgetKeepCustomRules(t *testing.T) {
	in := usecase.AnalyzeChatInput{
		Messages:    []domain.Message{msg(41, domain.MessageDirectionIn, "Прошу вернуть оплату по ZX-71492", baseTime)},
		CustomRules: []domain.AlertRule{{ID: 8, Revision: 2, Condition: "Запрос возврата", IsActive: true}},
	}
	for index := range 500 {
		handles := make([]string, 10)
		for i := range handles {
			handles[i] = fmt.Sprintf("@t%04d", index*len(handles)+i)
		}
		in.AvailableTags = append(in.AvailableTags, domain.Tag{ID: int64(index + 1), Name: strings.Join(handles, " ")})
	}
	in.AvailableTags[len(in.AvailableTags)-1].Name = "Договор № ZX-71492"
	response := analysisJSON(t, func(analysis map[string]any) {
		analysis["matched_rules"] = json.RawMessage(`[{"rule_id":8,"message_index":1}]`)
		analysis["suggested_tags"] = json.RawMessage(`[{"tag_id":1,"message_index":1}]`)
	})
	server := newStubServer(t, respondWith(http.StatusOK, envelope(t, response), nil))
	client := newTestClient(t, server.srv.URL, testTimeout, testMaxChars)
	result, err := client.AnalyzeChat(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	sent := decodeSentRequest(t, server.lastRequest(t))
	user := sent.Messages[1].Content
	if strings.Contains(user, "ZX-71492") || !pseudonymToken.MatchString(user) {
		t.Error("dropping the tag catalogue exposed a repeated contract number")
	}
	if server.calls.Load() != 1 || sent.Messages[0].Content != systemPrompt+customAlertInstructions ||
		!strings.Contains(user, customAlertRulesHeading) || strings.Contains(user, availableTagsHeading) || strings.Contains(user, "@t0000") {
		t.Error("fallback did not keep only the transcript and custom rules")
	}
	if want := []domain.CustomAlertMatch{{RuleID: 8, RuleRevision: 2, MessageID: 41}}; !reflect.DeepEqual(result.CustomMatches, want) ||
		len(result.SuggestedTagIDs) != 0 {
		t.Errorf("unexpected fallback result: %+v", result)
	}
}
