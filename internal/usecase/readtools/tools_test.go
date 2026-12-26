package readtools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type alertsContent struct {
	Alerts    []alertView `json:"alerts"`
	Total     int         `json:"total"`
	Truncated bool        `json:"truncated"`
}

func TestToolsExcludeConfirmedPersonalChat(t *testing.T) {
	w := newWorld()
	w.chats[0].Tags = []domain.Tag{{Slug: domain.PersonalChatTagSlug, Source: domain.TagSourceManual, State: domain.TagStateActive}}
	w.chats[1].Tags = []domain.Tag{{Slug: domain.PersonalChatTagSlug, Source: domain.TagSourceAuto, State: domain.TagStateSuggested}}
	w.messages[ownChat][0].Text = "W3-PRIVATE"
	w.summaries[ownChat] = &domain.ChatSummary{Topic: "W3-PRIVATE"}
	// Even a full page of service notifications must not displace working alerts.
	for range maxAlerts {
		w.alerts = append([]domain.Alert{{CompanyID: 1, ChatID: ownChat, Type: domain.AlertTypePersonalChat}}, w.alerts...)
	}
	catalog := w.catalog()
	for _, source := range []domain.AccessSource{domain.AccessSourceAssistant, domain.AccessSourceMCP} {
		t.Run(string(source), func(t *testing.T) {
			ctx := domain.WithAccessSource(ownerCtx(1), source)
			for tool, args := range map[string]string{
				ToolSearchChats: "", ToolSearchMessages: `{"query":"сообщение"}`, ToolListAlerts: "",
			} {
				result := mustCall(t, catalog, ctx, tool, args)
				if !slices.Equal(chatIDs(result), []int64{foreignChat}) {
					t.Fatalf("%s: want only unconfirmed chat, got %+v", tool, result.Chats)
				}
				for _, hidden := range []string{"W3-PRIVATE", "Анна Первая", "anna_first", "101"} {
					if strings.Contains(string(result.Content), hidden) || slices.Contains(result.SensitiveValues, hidden) {
						t.Fatalf("%s: private data leaked in %+v", tool, result)
					}
				}
				if tool == ToolListAlerts {
					got := decodeContent[alertsContent](t, result)
					if got.Total != 1 || len(got.Alerts) != 1 || got.Truncated {
						t.Fatalf("private alerts affected counts: %+v", got)
					}
				}
			}
			result, err := catalog.Call(ctx, ToolGetChatDetails, json.RawMessage(`{"chat_id":101}`))
			if !errors.Is(err, domain.ErrNotFound) || result.Content != nil || len(result.Chats) != 0 || len(w.readLog) != 0 {
				t.Fatalf("direct personal chat read: %+v, %v, log=%v", result, err, w.readLog)
			}
		})
	}
}

func TestSearchChats(t *testing.T) {
	w := newWorld()
	result := mustCall(t, w.catalog(), managerCtx(1, 10), ToolSearchChats, `{"query":" скидка ","status":"unhappy","tag":"vip","unanswered":true,
		"problematic":true,"from":"2026-03-01","to":"2026-03-10T10:00:00+03:00","limit":null}`)
	f := w.lastFilter
	if f.CompanyID != 1 || f.EmployeeID == nil || *f.EmployeeID != 10 || f.Query != "скидка" ||
		f.Status == nil || *f.Status != domain.ChatStatusUnhappy || !slices.Equal(f.Tags, []string{"vip"}) ||
		!f.UnansweredOnly || !f.ProblematicOnly || f.Limit != 10 ||
		f.From.Format(time.RFC3339) != "2026-03-01T00:00:00Z" || f.To.Format(time.RFC3339) != "2026-03-10T00:00:00Z" {
		t.Fatalf("unexpected filter %+v", f)
	}
	want := domain.ToolChat{
		ID: ownChat, ContactName: "Анна Первая", Status: domain.ChatStatusUnhappy,
		Reason: "Соответствует фильтрам: статус «Негатив», тег «vip», ждёт ответа, проблемный, " +
			"активность с 2026-03-01, активность по 2026-03-10, запрос «скидка»",
	}
	if len(result.Chats) != 1 || result.Chats[0] != want {
		t.Fatalf("unexpected chats %+v", result.Chats)
	}
	if !slices.Equal(result.SensitiveValues, []string{"Анна Первая", "anna_first"}) {
		t.Fatalf("unexpected sensitive values %q", result.SensitiveValues)
	}
	for _, hidden := range []string{"СЕКРЕТНЫЙ", "5550001112", "telegram_user_id", "last_message_text"} {
		if strings.Contains(string(result.Content), hidden) {
			t.Fatalf("content exposes %q: %s", hidden, result.Content)
		}
	}
	if len(w.readLog)+len(w.searchLog) != 0 {
		t.Fatal("search_chats returns no messages and must not be journaled")
	}
}

func TestGetChatDetailsReturnsLatestMessagesAndAuditsOnce(t *testing.T) {
	w := newWorld()
	c := w.catalog()
	result := mustCall(t, c, managerCtx(1, 10), ToolGetChatDetails, `{"chat_id":101,"messages_limit":2}`)
	got := decodeContent[chatDetailsView](t, result)
	if got.Summary != nil || got.Truncated || len(got.Messages) != 2 ||
		got.Messages[0].Text != "сообщение 2 чата 101" || got.Messages[1].Text != "сообщение 3 чата 101" {
		t.Fatalf("expected the latest messages without a summary, got %s", result.Content)
	}
	if !slices.Equal(w.readLog, []int64{ownChat}) || len(w.searchLog) != 0 {
		t.Fatalf("expected exactly one journal record, got %v and %v", w.readLog, w.searchLog)
	}
	if result.Chats[0].Reason != "Открыт ассистентом" {
		t.Fatalf("unexpected reason %q", result.Chats[0].Reason)
	}

	w.summaries[ownChat] = &domain.ChatSummary{ChatID: ownChat, Topic: "Скидка", Risk: domain.RiskHigh, GeneratedAt: baseTime}
	w.messages[ownChat] = nil
	got = decodeContent[chatDetailsView](t, mustCall(t, c, ownerCtx(1), ToolGetChatDetails, `{"chat_id":101}`))
	if got.Summary == nil || got.Summary.Topic != "Скидка" || got.Messages == nil {
		t.Fatalf("expected a summary and an empty message list, got %+v", got)
	}
}

func TestSearchMessagesGroupsChatsAndReportsDegradation(t *testing.T) {
	w := newWorld()
	result := mustCall(t, w.catalog(), ownerCtx(1), ToolSearchMessages, `{"query":"сообщение","limit":4}`)
	content := decodeContent[struct {
		Messages []messageHitView `json:"messages"`
		ModeUsed string           `json:"mode_used"`
		Degraded bool             `json:"degraded"`
	}](t, result)
	if !result.Degraded || !content.Degraded || content.ModeUsed != "postgres" || len(content.Messages) != 4 ||
		content.Messages[0].Status != domain.ChatStatusUnhappy {
		t.Fatalf("unexpected content %s", result.Content)
	}
	if !slices.Equal(chatIDs(result), []int64{ownChat, foreignChat}) || result.Chats[0].Reason != "Сообщение: «сообщение 1 чата 101»" {
		t.Fatalf("unexpected chats %+v", result.Chats)
	}
	if len(w.searchLog) != 1 || !slices.Equal(w.searchLog[0], []int64{ownChat, foreignChat}) || len(w.readLog) != 0 {
		t.Fatalf("expected exactly one search record, got %v and %v", w.searchLog, w.readLog)
	}

	_, err := w.catalog().Call(ownerCtx(1), ToolSearchMessages, json.RawMessage(`{"query":"x","mode":"vector"}`))
	if !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("explicit mode without a backend: got %v", err)
	}
}

func TestListAlertsCustomSnapshots(t *testing.T) {
	w := newWorld()
	id := int64(7)
	alert := domain.Alert{ID: 42, CompanyID: 1, ChatID: ownChat, Type: domain.AlertTypeCustom,
		RuleID: &id, RuleName: "Возврат", RuleCondition: `Запрос "возврат" по договору № АБ-42`, CreatedAt: baseTime, ResolvedAt: &baseTime}
	w.alerts = append(w.alerts, alert)
	c := w.catalog()
	for _, ctx := range []context.Context{ownerCtx(1), managerCtx(1, 10)} {
		res := mustCall(t, c, ctx, ToolListAlerts, `{"type":"custom","resolved":"true"}`)
		got := decodeContent[alertsContent](t, res)
		if got.Total != 1 || len(got.Alerts) != 1 || len(res.Chats) != 1 || res.Chats[0].Reason != "Алерт: Возврат (закрыт)" {
			t.Fatalf("unexpected custom alert: %+v, %+v", got, res.Chats)
		}
		v := got.Alerts[0]
		if v.RuleID == nil || *v.RuleID != id || v.RuleName != alert.RuleName || v.RuleCondition != alert.RuleCondition {
			t.Fatalf("missing snapshot: %+v", v)
		}
	}
	for _, ctx := range []context.Context{ownerCtx(2), managerCtx(1, 20)} {
		got := decodeContent[alertsContent](t, mustCall(t, c, ctx, ToolListAlerts, `{"type":"custom","resolved":"all"}`))
		if got.Total != 0 || len(got.Alerts) != 0 {
			t.Fatalf("foreign alert: %+v", got)
		}
	}
	if _, err := c.Call(ownerCtx(1), ToolListAlerts, json.RawMessage(`{"type":"personal_chat"}`)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("unexpected personal filter result: %v", err)
	}
}

func TestListAlerts(t *testing.T) {
	w := newWorld()
	resolvedAt := baseTime.Add(time.Hour)
	w.alerts = []domain.Alert{{ID: 1, CompanyID: 1, ChatID: ownChat, Type: domain.AlertTypeNoReply, CreatedAt: baseTime, ResolvedAt: &resolvedAt}}
	for id := int64(2); id <= 30; id++ {
		w.alerts = append(w.alerts, domain.Alert{ID: id, CompanyID: 1, ChatID: ownChat, Type: domain.AlertTypeUrgent, CreatedAt: baseTime})
	}
	for _, tc := range []struct {
		args, reason string
		count, total int
	}{
		{`{}`, "Алерт: срочно", 20, 29},
		{`{"resolved":"true"}`, "Алерт: нет ответа (закрыт)", 1, 1},
		{`{"resolved":"all"}`, "Алерт: нет ответа (закрыт), срочно", 20, 30},
		{`{"resolved":"all","type":"no_reply"}`, "Алерт: нет ответа (закрыт)", 1, 1},
	} {
		result := mustCall(t, w.catalog(), ownerCtx(1), ToolListAlerts, tc.args)
		got := decodeContent[alertsContent](t, result)
		if len(got.Alerts) != tc.count || got.Total != tc.total || got.Truncated != (tc.total > tc.count) ||
			len(result.Chats) != 1 || result.Chats[0].Reason != tc.reason {
			t.Errorf("%s: got %d of %d (truncated %v), chats %+v", tc.args, len(got.Alerts), got.Total, got.Truncated, result.Chats)
		}
	}
}

// Доступ отозван после получения списка: чат исчезает и из Content, и из Chats.
func TestRevokedChatIsDropped(t *testing.T) {
	for tool, args := range map[string]string{
		ToolSearchChats: `{}`, ToolSearchMessages: `{"query":"сообщение"}`, ToolListAlerts: `{}`,
	} {
		for name, revoke := range map[string]func(w *world){
			"reassigned": func(w *world) { w.accounts[1].EmployeeID = 20 },
			"deleted":    func(w *world) { w.chats = w.chats[1:] },
		} {
			t.Run(tool+"/"+name, func(t *testing.T) {
				w := newWorld()
				w.accounts[2].EmployeeID = 10
				w.afterList = func() { revoke(w) }
				result := mustCall(t, w.catalog(), managerCtx(1, 10), tool, args)
				if !slices.Equal(chatIDs(result), []int64{foreignChat}) {
					t.Fatalf("unexpected chats %+v", result.Chats)
				}
				if content := string(result.Content); strings.Contains(content, "101") || strings.Contains(content, "Анна") {
					t.Fatalf("revoked chat is exposed: %s", content)
				}
				if slices.Contains(result.SensitiveValues, "Анна Первая") {
					t.Fatalf("revoked contact is exposed: %q", result.SensitiveValues)
				}
				if tool == ToolListAlerts && !strings.Contains(string(result.Content), `"total":1,"truncated":false`) {
					t.Fatalf("revoked alert is counted: %s", result.Content)
				}
			})
		}
	}
}

type failingChats struct {
	ChatReader
	err error
}

func (f failingChats) ListByFilter(context.Context, domain.ChatFilter) ([]domain.Chat, error) {
	return []domain.Chat{{ID: 1}}, nil
}

func (f failingChats) GetDetails(context.Context, int64, int64) (*usecase.ChatDetails, error) {
	return nil, f.err
}

func TestEnrichmentErrorIsReturned(t *testing.T) {
	failure := errors.New("database is down")
	_, err := NewCatalog(Dependencies{Chats: failingChats{err: failure}}).Call(ownerCtx(1), ToolSearchChats, nil)
	if !errors.Is(err, failure) {
		t.Fatalf("got %v", err)
	}
}

func TestContentSizeIsLimited(t *testing.T) {
	w := newWorld()
	long := strings.Repeat(`"слово"\ `, 400)
	w.messages[ownChat] = nil
	for n := range 60 {
		w.messages[ownChat] = append(w.messages[ownChat], domain.Message{
			ID: int64(n + 1), ChatID: ownChat, Direction: domain.MessageDirectionOut, Text: fmt.Sprintf("номер %d %s", n+1, long), SentAt: baseTime,
		})
	}
	w.summaries[ownChat] = &domain.ChatSummary{Topic: long, Agreements: long, NextStep: long, OpenQuestions: long, Risk: domain.RiskLow}
	w.alerts = nil
	for id := range int64(20) {
		w.alerts = append(w.alerts, domain.Alert{ID: id + 1, CompanyID: 1, ChatID: ownChat, Type: domain.AlertTypeUrgent, CreatedAt: baseTime})
	}

	c := w.catalog()
	result := mustCall(t, c, ownerCtx(1), ToolGetChatDetails, `{"chat_id":101,"messages_limit":50}`)
	if size := utf8.RuneCount(result.Content); size > DefaultMaxContentChars {
		t.Fatalf("content has %d characters", size)
	}
	got := decodeContent[chatDetailsView](t, result)
	last := got.Messages[len(got.Messages)-1]
	if !got.Truncated || got.Summary == nil || len(got.Messages) < 2 || !strings.HasPrefix(last.Text, "номер 60 ") ||
		!last.TextTruncated || utf8.RuneCountInString(last.Text) > maxMessageRunes {
		t.Fatalf("expected the latest shortened messages, got %d, last %q", len(got.Messages), last.Text)
	}

	deps := c.deps
	deps.MaxContentChars = 1
	c = NewCatalog(deps)
	result = mustCall(t, c, ownerCtx(1), ToolGetChatDetails, `{"chat_id":101,"messages_limit":50}`)
	got = decodeContent[chatDetailsView](t, result)
	if utf8.RuneCount(result.Content) > MinMaxContentChars || !got.Truncated || got.Messages == nil || len(result.Chats) != 1 {
		t.Fatalf("the minimal limit must keep the chat, got %s", result.Content)
	}
	result = mustCall(t, c, ownerCtx(1), ToolListAlerts, ``)
	alerts := decodeContent[alertsContent](t, result)
	if utf8.RuneCount(result.Content) > MinMaxContentChars || len(alerts.Alerts) == 0 || len(alerts.Alerts) == 20 ||
		alerts.Total != 20 || !alerts.Truncated {
		t.Fatalf("expected a shortened alert list, got %s", result.Content)
	}
}

// Чаты, не поместившиеся в Content, не становятся карточками.
func TestTrimmedItemsHaveNoCards(t *testing.T) {
	w := newWorld()
	w.contacts[1].Name = strings.Repeat("Очень длинное имя ", 20)
	for id := int64(1001); id <= 1018; id++ {
		w.chats = append(w.chats, domain.Chat{ID: id, AccountID: 1, ContactID: 1, Status: domain.ChatStatusNewLead, LastMessageAt: baseTime})
	}
	deps := w.catalog().deps
	deps.MaxContentChars = MinMaxContentChars
	result := mustCall(t, NewCatalog(deps), ownerCtx(1), ToolSearchChats, `{"limit":20}`)
	content := decodeContent[struct {
		Chats     []chatView `json:"chats"`
		Truncated bool       `json:"truncated"`
	}](t, result)
	if !content.Truncated || len(content.Chats) == 0 || len(content.Chats) != len(result.Chats) || len(result.Chats) >= 20 {
		t.Fatalf("content has %d chats, result has %d", len(content.Chats), len(result.Chats))
	}
	if name := result.Chats[0].ContactName; utf8.RuneCountInString(name) > maxNameRunes || !slices.Contains(result.SensitiveValues, name) {
		t.Fatalf("shortened name %q must be sensitive: %q", name, result.SensitiveValues)
	}
}

// Известные имена должны находиться в Content буквально, иначе адаптер внешней
// LLM не сможет их скрыть.
func TestSensitiveValuesMatchContent(t *testing.T) {
	w := newWorld()
	w.contacts[1].Name = "Анна  \"Ёлка\" <A&B>\n"
	w.messages[ownChat] = []domain.Message{{
		ID: 1, ChatID: ownChat, Direction: domain.MessageDirectionIn, Text: "Привет\nanna_first пишет", SentAt: baseTime,
	}}
	const args = `{"chat_id":101}`
	result := mustCall(t, w.catalog(), ownerCtx(1), ToolGetChatDetails, args)
	for _, want := range []string{`Анна "Ёлка" <A&B>`, `Анна \"Ёлка\" <A&B>`, "anna_first"} {
		if !slices.Contains(result.SensitiveValues, want) {
			t.Errorf("missing %q in %q", want, result.SensitiveValues)
		}
	}
	for _, want := range []string{`Анна \"Ёлка\" <A&B>`, "Привет anna_first"} {
		if !strings.Contains(string(result.Content), want) {
			t.Errorf("missing %q in %s", want, result.Content)
		}
	}

	w.contacts[1].Name = ""
	if got := mustCall(t, w.catalog(), ownerCtx(1), ToolGetChatDetails, args); got.Chats[0].ContactName != "@anna_first" {
		t.Errorf("unexpected name %q", got.Chats[0].ContactName)
	}
	delete(w.contacts, 1)
	got := mustCall(t, w.catalog(), ownerCtx(1), ToolGetChatDetails, args)
	if got.Chats[0].ContactName != unnamedContact || len(got.SensitiveValues) != 0 {
		t.Errorf("unexpected result without a contact %+v", got)
	}
}
