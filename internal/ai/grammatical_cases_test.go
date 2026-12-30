package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
)

type caseProvider struct{ calls int }

func (*caseProvider) Recognize(_ context.Context, texts []string) ([][]Entity, error) {
	out := make([][]Entity, len(texts))
	for i, text := range texts {
		if start := strings.Index(text, "Иван"); start >= 0 {
			out[i] = []Entity{{Start: start, End: start + len("Иван"), Kind: "PERSON"}}
		}
	}
	return out, nil
}

func (p *caseProvider) Inflect(_ context.Context, items []inflection) ([]string, error) {
	p.calls++
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = map[string]string{"NOM": "Иван", "DAT": "Ивану", "INS": "Иваном"}[item.Case]
	}
	return out, nil
}

func TestAssistantCasesStayOutOfHistory(t *testing.T) {
	s := scriptedSession(t, func(body string, sent []assistantMessage) map[string]any {
		if len(sent) != 2 || !strings.Contains(*sent[0].Content, `"marker"`) || strings.Contains(body, "Иван") {
			t.Error("wrong system instruction or unmasked input")
		}
		token := pseudonymToken.FindString(*sent[1].Content)
		answer := fmt.Sprintf(`{"answer":"%s на связи. Позвоните %s.","cases":{"PERSON":["NOM","DAT"],"LOCATION":[]}}`, token, token)
		return textReply("```json\n" + answer + "\n```")
	})
	p := &caseProvider{}
	s.client.SetRecognizer(p)
	reply := mustChat(t, s, domain.AssistantMessage{Role: domain.AssistantRoleSystem, Content: "Инструкция"}, userMessage("Иван"))
	if reply.Content != "Иван на связи. Позвоните Ивану." || p.calls != 1 {
		t.Fatalf("unexpected reply %q, calls %d", reply.Content, p.calls)
	}
	masked, err := s.maskMessages(context.Background(), []domain.AssistantMessage{{Role: domain.AssistantRoleAssistant, Content: reply.Content}})
	if err != nil || pseudonymToken.ReplaceAllString(*masked[0].Content, "#") != "# на связи. Позвоните #." {
		t.Fatal("answer was not masked correctly for history")
	}
}

func TestAssistantCasesFallbackAndTools(t *testing.T) {
	for _, content := range []string{"Ответ", `{"answer":"Ответ"}`, `{"answer":"Ответ","cases":"DAT"}`} {
		got, codes, err := parseAssistantAnswer(content)
		if err != nil || got != "Ответ" || len(codes) != 0 {
			t.Errorf("fallback failed %q, %v, %v", got, codes, err)
		}
	}
	if _, _, err := parseAssistantAnswer(`{"cases":[]}`); !errors.Is(err, domain.ErrBadGateway) {
		t.Error("metadata without text should not be shown")
	}
	s := scriptedSession(t, func(_ string, sent []assistantMessage) map[string]any {
		token := pseudonymToken.FindString(*sent[1].Content)
		return toolCallReply("1", "search", fmt.Sprintf(`{"query":"%s"}`, token))
	})
	p := &caseProvider{}
	s.client.SetRecognizer(p)
	reply := mustChat(t, s, userMessage("Иван"))
	if p.calls != 0 || len(reply.ToolCalls) != 1 || reply.ToolCalls[0].Arguments != `{"query":"Иван"}` {
		t.Fatal("unexpected inflection of tool arguments")
	}
}

func TestLongAssistantAnswerKeepsRepeatedCasesLocal(t *testing.T) {
	long := strings.Repeat("Проверьте срок и адрес доставки. ", 120) + "\n"
	s := scriptedSession(t, func(body string, sent []assistantMessage) map[string]any {
		token := pseudonymToken.FindString(*sent[1].Content)
		// Four occurrences, but only three cases. No parallel array to align.
		answer, err := json.Marshal(map[string]any{"answer": []any{
			long, map[string]string{"marker": token, "case": "DAT"},
			" передан договор. Получатель — ", map[string]string{"marker": token},
			". Согласуйте дату с ", map[string]string{"marker": token, "case": "INS"},
			". Позвоните ", map[string]string{"marker": token, "case": "DAT"}, ".",
		}})
		if err != nil {
			t.Error(err)
		}
		return textReply("```json\n" + string(answer) + "\n```")
	})
	p := &caseProvider{}
	s.client.SetRecognizer(p)
	reply := mustChat(t, s, userMessage("Иван"))
	if p.calls != 1 || reply.Content != long+"Ивану передан договор. Получатель — Иван. Согласуйте дату с Иваном. Позвоните Ивану." {
		t.Fatal("case, spacing or batch count mismatch")
	}
	got := s.replies[reply.Content]
	if strings.Contains(got, "Иван") || strings.Contains(got, "marker") || len(pseudonymToken.FindAllString(got, -1)) != 4 {
		t.Fatal("expected only masked prose in history")
	}
}

func TestAssistantPartsRejectForgedOrSplitMarkers(t *testing.T) {
	p, err := newPseudonymiser()
	if err != nil {
		t.Fatal(err)
	}
	p.kinds = map[string]string{"Иван": "PERSON", "P. Smith": "PERSON", "Москве": "LOCATION"}
	name, unsupported, city := p.token("Иван"), p.token("P. Smith"), p.token("Москве")
	parts := []any{
		name[:9], name[9:], ", ", map[string]string{"marker": name[1:], "case": "DAT"},
		", ", map[string]string{"marker": "[PERSON_ABCDEFGHIJKL_999]", "case": "DAT"},
		". ", name, " и ", map[string]string{"marker": name, "case": "BAD"},
		", ", map[string]any{"marker": name, "case": 15},
		", ", map[string]string{"marker": unsupported, "case": "INS"},
		". Город — ", map[string]string{"marker": city, "case": "NOM"},
		". С ", map[string]string{"marker": name, "case": "INS"}, ".",
	}
	raw, err := json.Marshal(parts)
	if err != nil {
		t.Fatal(err)
	}
	text, codes, err := parseAssistantAnswer(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	stub := morphologyStub{apply: func(items []inflection) ([]string, error) {
		if !slices.Equal(items, []inflection{{"Москве", "LOCATION", "NOM"}, {"Иван", "PERSON", "INS"}}) {
			t.Fatal("unexpected data sent for inflection")
		}
		return []string{"Москва", "Иваном"}, nil
	}}
	got := p.restoreFields(t.Context(), stub, []string{text}, [][]string{codes})
	if got[0] != "[скрыто], [скрыто], [скрыто]. Иван и Иван, Иван, P. Smith. Город — Москва. С Иваном." {
		t.Fatalf("unexpected restoration: %s", got[0])
	}
}

func TestAssistantPartsInvalidShape(t *testing.T) {
	for _, content := range []string{
		`{"answer":[]}`, `{"answer":[null]}`, `{"answer":[{"case":"DAT"}]}`, `{"answer":[" ",1]}`,
		`["Текст ",{"marker":"[PERSON_ABCDEFGHIJKL_1]","case":"DAT"}`, `[ {"marker":`,
	} {
		if _, _, err := parseAssistantAnswer(content); !errors.Is(err, domain.ErrBadGateway) {
			t.Errorf("accepted invalid parts: %s", content)
		}
	}
	const plain = "[PERSON_ABCDEFGHIJKL_1] на связи"
	if got, _, err := parseAssistantAnswer(plain); err != nil || got != plain {
		t.Fatal("plain answer starting with a marker rejected")
	}
}

func TestSummaryCasesArePerField(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var sent sentRequest
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil || len(sent.Messages) != 2 || !strings.Contains(sent.Messages[0].Content, `"cases"`) {
			t.Error("missing cases instruction")
			http.Error(w, "bad input", 400)
			return
		}
		token := pseudonymToken.FindString(sent.Messages[1].Content)
		content := analysisJSON(t, func(obj map[string]any) {
			obj["topic"], obj["agreements"], obj["next_step"], obj["open_questions"] = token, token, token, token
			obj["cases"] = map[string]any{
				"topic":          map[string][]string{"PERSON": {"NOM"}},
				"agreements":     false,
				"next_step":      map[string][]string{"PERSON": {"DAT"}},
				"open_questions": map[string][]string{"PERSON": {"INS"}},
			}
		})
		respondWith(200, envelope(t, content), nil)(w, r)
	}))
	t.Cleanup(server.Close)
	client := newTestClient(t, server.URL, testTimeout, testMaxChars)
	p := &caseProvider{}
	client.SetRecognizer(p)
	in := testInput()
	in.Messages[0].Text = "Иван"
	got, err := client.AnalyzeChat(context.Background(), in)
	if err != nil || got.Topic != "Иван" || got.Agreements != "Иван" || got.NextStep != "Ивану" || got.OpenQuestions != "Иваном" || p.calls != 1 || calls.Load() != 1 {
		t.Fatalf("unexpected analysis %+v, %v", got, err)
	}
}

func TestCasesByKindInterleaved(t *testing.T) {
	const msg = "Доставить [CONTRACT_ABCDEFGHIJKL_1] лично [PERSON_ABCDEFGHIJKL_2] в [LOCATION_ABCDEFGHIJKL_3]. [PERSON_ABCDEFGHIJKL_2] живёт в [LOCATION_ABCDEFGHIJKL_3]."
	got := parseCases(msg, json.RawMessage(`{"LOCATION":["ACC","PRE"],"PERSON":["DAT","NOM"]}`))
	if !slices.Equal(got, []string{"DAT", "ACC", "NOM", "PRE"}) {
		t.Errorf("incorrect occurrence order: %v", got)
	}
	for _, bad := range []string{
		`{"LOCATION":["ACC","PRE","GEN"],"PERSON":["DAT"]}`,
		`["DAT","ACC","NOM","PRE"]`,
	} {
		if got := parseCases(msg, json.RawMessage(bad)); len(got) != 0 {
			t.Errorf("accepted misaligned case metadata %q", bad)
		}
	}
	for _, badPerson := range []string{`["DAT"]`, `["DAT","NOM","INS"]`, `["DAT","BAD"]`, `["DAT",12]`, `null`} {
		got := parseCases(msg, json.RawMessage(`{"LOCATION":["ACC","PRE"],"PERSON":`+badPerson+`}`))
		if !slices.Equal(got, []string{"", "ACC", "", "PRE"}) {
			t.Errorf("bad PERSON array %s affected locations: %v", badPerson, got)
		}
	}
	if got := parseCases(msg, json.RawMessage(`{"PERSON":["DAT","NOM"],"LOCATION":[]}`)); !slices.Equal(got, []string{"DAT", "", "NOM", ""}) {
		t.Errorf("missing locations affected names: %v", got)
	}
}
