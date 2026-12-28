package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

func pseudonymTestClient(t *testing.T, maxChars int, response func(string) map[string]string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var sent sentRequest
		if err := json.NewDecoder(req.Body).Decode(&sent); err != nil || len(sent.Messages) != 2 {
			t.Errorf("invalid provider request: %v", err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		values := response(sent.Messages[1].Content)
		body := analysisJSON(t, func(analysis map[string]any) {
			for field, value := range values {
				analysis[field] = value
			}
		})
		respondWith(http.StatusOK, envelope(t, body), nil)(w, req)
	}))
	t.Cleanup(server.Close)
	return newTestClient(t, server.URL, testTimeout, maxChars)
}

func TestAnalyzeChat_PseudonymisesMessagesAndPreviousThenRestores(t *testing.T) {
	const (
		person   = "Анна Котова"
		company  = "Маяк"
		contract = "К-2026/7.02_A"
		email    = "lead+test@example.invalid"
		handle   = "@_lead_test"
		phone    = "+7 (900) 123-45-67"
		text     = "Меня зовут " + person + ". ООО „" + company + "“. Договор №" + contract +
			". Email: " + email + ". Telegram: " + handle + ". Номер: " + phone +
			". Встреча 2026-03-10, бюджет 1 500 000 000 руб. Чужая метка " + examplePseudonym
	)
	client := pseudonymTestClient(t, testMaxChars, func(content string) map[string]string {
		for _, value := range []string{person, company, contract, email, handle, phone, examplePseudonym} {
			if strings.Contains(content, value) {
				t.Errorf("original value leaked to the provider: %q", value)
			}
		}
		if !strings.Contains(content, "Встреча 2026-03-10, бюджет 1 500 000 000 руб. Чужая метка "+concealedValue) {
			t.Errorf("date, budget or reserved marker handled incorrectly")
		}
		_, message, _ := strings.Cut(content, "Клиент: Меня зовут ")
		tokens := pseudonymToken.FindAllString(message, -1)
		if len(tokens) != 6 {
			t.Errorf("expected six full pseudonyms in the message, got %d", len(tokens))
			return nil
		}
		for i, kind := range []string{"PERSON", "LEGAL", "CONTRACT", "EMAIL", "TELEGRAM", "PHONE"} {
			if !strings.HasPrefix(tokens[i], "["+kind+"_") {
				t.Errorf("token %d: want %s, got %q", i, kind, tokens[i])
			}
		}
		if !strings.Contains(content, "Поставщик [ORG_") || strings.Count(content, tokens[1]) != 1 {
			t.Error("bare company and legal name must have separate markers")
		}
		for _, repeated := range []string{tokens[0], tokens[2]} {
			if strings.Count(content, repeated) != 2 {
				t.Errorf("the previous summary and the message did not share token %q", repeated)
			}
		}
		return map[string]string{
			"topic":              tokens[0] + " из " + tokens[1],
			"agreements":         tokens[2],
			"next_step":          tokens[3] + " / " + tokens[4] + " / " + tokens[5],
			"open_questions":     "Поддельная метка " + examplePseudonym,
			"client_reply_state": string(usecase.ClientReplyClosed),
		}
	})
	in := usecase.AnalyzeChatInput{
		Messages: []domain.Message{msg(1, domain.MessageDirectionIn, text, baseTime)},
		Previous: &domain.ChatSummary{Topic: person, Agreements: "Поставщик " + company, NextStep: contract},
	}
	result, err := client.AnalyzeChat(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if result.Topic != person+" из ООО „"+company+"“" || result.Agreements != contract ||
		result.NextStep != email+" / "+handle+" / "+phone ||
		result.OpenQuestions != "Поддельная метка "+concealedValue || result.ClientReplyState != usecase.ClientReplyClosed {
		t.Errorf("unexpected restored analysis: %+v", result)
	}
	if in.Messages[0].Text != text || in.Previous.Topic != person || in.Previous.NextStep != contract {
		t.Error("pseudonymisation mutated the original analysis input")
	}
}

func TestAnalyzeChat_TypedNERIncludesRulesAndTags(t *testing.T) {
	const message = "✉ Мила ждёт ответ. Маяк, Тула."
	client := pseudonymTestClient(t, testMaxChars, func(content string) map[string]string {
		for _, raw := range []string{"Мила", "Маяк", "Тула"} {
			if strings.Contains(content, raw) {
				t.Errorf("unprotected %s", raw)
			}
		}
		tokens := pseudonymToken.FindAllString(content, -1)
		if len(tokens) != 5 || tokens[1] != tokens[3] || tokens[2] != tokens[4] {
			t.Errorf("unexpected marker reuse: %v", tokens)
			return nil
		}
		for i, kind := range []string{"PERSON", "ORG", "LOCATION"} {
			if !strings.HasPrefix(tokens[i], "["+kind+"_") {
				t.Errorf("expected %s", kind)
			}
		}
		return map[string]string{
			"topic":          strings.Join(tokens[:3], ", "),
			"open_questions": strings.Replace(tokens[0], "PERSON", "ORG", 1),
		}
	})
	calls := 0
	client.SetRecognizer(assistantRecognizer(func(_ context.Context, texts []string) ([][]Entity, error) {
		calls++
		if len(texts) != 3 || texts[0] != message || texts[1] != "Маяк" || texts[2] != "Тула" {
			t.Fatalf("expected one batch including the rule and tag: %q", texts)
		}
		return [][]Entity{
			{{Start: len("✉ "), End: len("✉ Мила"), Kind: "PERSON"}},
			{{End: len("Маяк"), Kind: "ORG"}},
			{{End: len("Тула"), Kind: "LOCATION"}},
		}, nil
	}))
	got, err := client.AnalyzeChat(t.Context(), usecase.AnalyzeChatInput{
		Messages:      []domain.Message{msg(1, domain.MessageDirectionIn, message, baseTime)},
		CustomRules:   []domain.AlertRule{{ID: 1, IsActive: true, Revision: 1, Condition: "Маяк"}},
		AvailableTags: []domain.Tag{{ID: 1, Name: "Тула"}},
	})
	if err != nil || calls != 1 || got.Topic != "Мила, Маяк, Тула" || got.OpenQuestions != concealedValue {
		t.Fatalf("calls=%d result=%+v err=%v", calls, got, err)
	}
}

func TestRecognitionFailureBlocksAnalysisAndEmbeddings(t *testing.T) {
	s := newStubServer(t, respondWith(http.StatusOK, "", nil))
	c := newTestClient(t, s.srv.URL, testTimeout, testMaxChars)
	e := newTestEmbeddingClient(t, s.srv.URL, "bge-m3", 2, testTimeout)
	r := assistantRecognizer(func(_ context.Context, texts []string) ([][]Entity, error) {
		return nil, errors.New(texts[0])
	})
	c.SetRecognizer(r)
	e.SetRecognizer(r)
	_, analysisErr := c.AnalyzeChat(t.Context(), usecase.AnalyzeChatInput{
		Messages: []domain.Message{msg(1, domain.MessageDirectionIn, inputMarker, baseTime)},
	})
	_, embedErr := e.Embed(t.Context(), []string{inputMarker})
	_, queryErr := e.EmbeddingQueryRedacted(t.Context(), inputMarker)
	for _, err := range []error{analysisErr, embedErr, queryErr} {
		if !errors.Is(err, domain.ErrUnavailable) || strings.Contains(err.Error(), inputMarker) {
			t.Errorf("unexpected error: %v", err)
		}
	}
	if s.calls.Load() != 0 {
		t.Error("provider received unprotected request")
	}
}

func TestAnalyzeChat_PseudonymisesContractAfterCombinedMarkers(t *testing.T) {
	const number = "АБ-42"
	for _, label := range []string{"Договор № ", "Договор: № ", "Договор номер: ", "К договору — №", "Contract:#"} {
		t.Run(label, func(t *testing.T) {
			client := pseudonymTestClient(t, testMaxChars, func(content string) map[string]string {
				tokens := pseudonymToken.FindAllString(content, -1)
				if strings.Contains(content, number) || len(tokens) != 2 || tokens[0] != tokens[1] {
					t.Error("contract number must be replaced by the same token in the message and previous summary")
					return nil
				}
				if !strings.Contains(content, label+tokens[0]+". Договор: подписан.") {
					t.Error("contract label or adjacent text without digits changed")
				}
				return map[string]string{"topic": tokens[0]}
			})
			result, err := client.AnalyzeChat(t.Context(), usecase.AnalyzeChatInput{
				Messages: []domain.Message{msg(1, domain.MessageDirectionIn, label+number+". Договор: подписан.", baseTime)},
				Previous: &domain.ChatSummary{Topic: number},
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.Topic != number {
				t.Error("contract number was not restored")
			}
		})
	}
}

func TestAnalyzeChat_PseudonymisesCompleteEmailAddresses(t *testing.T) {
	tests := []string{
		"ali&ce/team?tag@example.invalid",
		`"Anna Kotova"@example.invalid`,
		`"Ann \"AK\" Kotova"@example.invalid`,
		"demo@example.xn--p1ai",
		"анна@пример.испытание",
	}
	for _, address := range tests {
		t.Run(address, func(t *testing.T) {
			client := pseudonymTestClient(t, testMaxChars, func(content string) map[string]string {
				tokens := pseudonymToken.FindAllString(content, -1)
				if len(tokens) != 2 || tokens[0] != tokens[1] {
					t.Errorf("expected one shared email marker in both fields: %s", content)
					return nil
				}
				if !strings.Contains(content, "- topic: Ранее <"+tokens[0]+">\n") ||
					!strings.Contains(content, "Клиент: Пишите на "+tokens[0]+". Спасибо!\n") {
					t.Errorf("address was not replaced completely, or adjacent punctuation was lost: %s", content)
				}
				return map[string]string{"topic": tokens[0]}
			})
			in := usecase.AnalyzeChatInput{
				Messages: []domain.Message{
					msg(1, domain.MessageDirectionIn, "Пишите на "+address+". Спасибо!", baseTime),
				},
				Previous: &domain.ChatSummary{Topic: "Ранее <" + address + ">"},
			}
			result, err := client.AnalyzeChat(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			if result.Topic != address {
				t.Errorf("restored address = %q, want %q", result.Topic, address)
			}
		})
	}
}

func TestAnalyzeChat_PseudonymisesValuesBelowLabels(t *testing.T) {
	const person, company, contract = "Анна Котова", "Маяк", "К-42"
	client := pseudonymTestClient(t, testMaxChars, func(content string) map[string]string {
		tokens := pseudonymToken.FindAllString(content, -1)
		if len(tokens) != 6 {
			t.Errorf("expected each repeated identifier to be masked: %s", content)
			return nil
		}
		if !strings.Contains(content, "Клиент: Контакт: "+tokens[0]+", Договор № "+tokens[1]+", "+tokens[2]+"\n") ||
			!strings.HasPrefix(tokens[2], "[LEGAL_") || !strings.HasPrefix(tokens[5], "[ORG_") {
			t.Errorf("identifier leaked or labels were lost: %s", content)
		}
		return map[string]string{"topic": strings.Join(tokens[3:], " / ")}
	})
	in := usecase.AnalyzeChatInput{
		Messages: []domain.Message{
			msg(1, domain.MessageDirectionIn, "Контакт:\r\n"+person+", Договор №\n"+contract+", ООО\u2028«"+company+"»", baseTime),
			msg(2, domain.MessageDirectionOut, person+" / "+contract+" / "+company, baseTime.Add(time.Minute)),
		},
	}
	result, err := client.AnalyzeChat(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if want := person + " / " + contract + " / " + company; result.Topic != want {
		t.Errorf("topic = %q, want %q", result.Topic, want)
	}
}

func TestAnalyzeChat_DamagedPseudonymIsConcealed(t *testing.T) {
	client := pseudonymTestClient(t, testMaxChars, func(content string) map[string]string {
		token := pseudonymToken.FindString(content)
		if token == "" {
			t.Error("expected a pseudonym")
			return nil
		}
		// Drop the first letter of the nonce, keeping the correct counter.
		broken := "[EMAIL_" + token[len("[EMAIL_")+1:]
		return map[string]string{"topic": broken + " / " + token}
	})
	result, err := client.AnalyzeChat(context.Background(), usecase.AnalyzeChatInput{
		Messages: []domain.Message{msg(1, domain.MessageDirectionIn, "mail@example.invalid", baseTime)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Topic != concealedValue+" / mail@example.invalid" {
		t.Errorf("unexpected topic %q", result.Topic)
	}
}

func TestPseudonymiser_DamagedMarkers(t *testing.T) {
	p, err := newPseudonymiser()
	if err != nil {
		t.Fatal(err)
	}
	token := p.token("valid")
	const legacy = "ABCDEFGHIJKLMNOPABCDEFGH"
	for _, marker := range []string{
		strings.Trim(token, "[]"),
		strings.TrimSuffix(token, "]"),
		strings.ToLower(token),
		token[:len(token)-4],
		"[" + token + "]",
		"[WRONG_" + p.prefix + "_1]",
		"[PERSON_1]",
		"⟦PS_PERSON_" + legacy + "_000001⟧",
		"⟦PS_PKEPFHAHKOPJGAMNPODAAEM_000001⟧",
		"⟦PS_" + legacy + "_01⟧",
		"⟦PS_" + legacy + "_0000O1⟧",
		"⟦ PS_ " + legacy + " _000001 ⟧",
		"⟦PS_" + legacy[:13],
		"[[PS_" + legacy + "_000001]]",
		"PS_" + legacy + "_000001",
		"PS_PERSON_" + legacy + "_000001",
		"⟦PS_ORG_" + legacy[:12],
	} {
		text := "PS_VERSION [PS_1] " + marker + ", " + token + "!"
		if got := p.restore(text); got != "PS_VERSION [PS_1] "+concealedValue+", valid!" {
			t.Errorf("unexpected restoration %q", got)
		}
	}
}

func TestCompactPseudonymsAreSessionScoped(t *testing.T) {
	makeSession := func() *pseudonymiser {
		p, err := newPseudonymiser()
		if err != nil {
			t.Fatal(err)
		}
		p.kinds = map[string]string{"Анна": "PERSON"}
		return p
	}
	p, other := makeSession(), makeSession()
	token := p.token("Анна")
	if !regexp.MustCompile(`^\[PERSON_[A-Z]{12}_1\]$`).MatchString(token) ||
		p.token("Анна") != token || p.token("другое") != "[VALUE_"+p.prefix+"_2]" {
		t.Fatal("invalid compact type, nonce or counter")
	}
	foreign := other.token("Анна")
	if foreign == token || p.restore(foreign) != concealedValue || other.restore(token) != concealedValue {
		t.Fatal("marker accepted across sessions")
	}
	if got := p.restore("Имя: " + token + ", " + token); got != "Имя: Анна, Анна" {
		t.Fatal(got)
	}
	const normal = "[PERSON] [EMAIL] [PHONE_NUMBER] [ORG_NAME] [PHONE_EXTENSION] [EMAIL_ADDRESS_WORK] [ORG_REGISTRATION] [CONTRACT_DESCRIPTION_LONG] VALUE_ID PS_VERSION"
	if got := p.restore(normal); got != normal {
		t.Errorf("changed ordinary labels: %q", got)
	}
}

func TestAnalyzeChat_DroppedPseudonymCannotBeRestored(t *testing.T) {
	client := pseudonymTestClient(t, len([]rune(examplePseudonym)), func(content string) map[string]string {
		tokens := pseudonymToken.FindAllString(content, -1)
		if len(tokens) != 1 || !strings.HasSuffix(tokens[0], "_2]") {
			t.Errorf("expected only the newest message's pseudonym")
			return nil
		}
		guessed := strings.TrimSuffix(tokens[0], "_2]") + "_1]"
		return map[string]string{"topic": guessed + " / " + tokens[0]}
	})
	in := usecase.AnalyzeChatInput{Messages: []domain.Message{
		msg(1, domain.MessageDirectionIn, "old@example.invalid", baseTime),
		msg(2, domain.MessageDirectionOut, "new@example.invalid", baseTime.Add(time.Minute)),
	}}
	result, err := client.AnalyzeChat(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if want := concealedValue + " / new@example.invalid"; result.Topic != want {
		t.Errorf("topic = %q, want %q", result.Topic, want)
	}
}

func TestAnalyzeChat_PseudonymIsNotSplitAtContextLimit(t *testing.T) {
	client := pseudonymTestClient(t, 16, func(content string) map[string]string {
		if strings.Contains(content, "[EMAIL_") || strings.Contains(content, "example.invalid") ||
			!strings.Contains(content, "Клиент: Почта \n") || !strings.Contains(content, "текст сообщения обрезан") {
			t.Errorf("truncated text contained part of a pseudonym or the original value: %s", content)
		}
		return nil
	})
	in := usecase.AnalyzeChatInput{Messages: []domain.Message{
		msg(1, domain.MessageDirectionIn, "Почта long@example.invalid", baseTime),
	}}
	if _, err := client.AnalyzeChat(context.Background(), in); err != nil {
		t.Fatal(err)
	}
}

func TestPseudonymiser_RestorationIsIsolatedAndSinglePass(t *testing.T) {
	first, err := newPseudonymiser()
	if err != nil {
		t.Fatal(err)
	}
	second, err := newPseudonymiser()
	if err != nil {
		t.Fatal(err)
	}
	original := first.token("first@example.invalid")
	nested := first.token(original)
	concurrent := second.token("second@example.invalid")
	first.onlySent(original + " " + nested)
	second.onlySent(concurrent)
	if first.restore(nested) != original || second.restore(original) != concealedValue || first.restore(concurrent) != concealedValue {
		t.Error("restoration resolved a nested token or one from another request")
	}
}

func TestAnalyzeChat_PseudonymisationLimitDoesNotCallProvider(t *testing.T) {
	server := newStubServer(t, respondWith(http.StatusOK, "", nil))
	client := newTestClient(t, server.srv.URL, testTimeout, testMaxChars)
	var in usecase.AnalyzeChatInput
	for i := range 100 {
		in.Messages = append(in.Messages, msg(int64(i+1), domain.MessageDirectionIn, fmt.Sprintf("test%d@example.invalid", i), baseTime))
	}
	in.Messages = append(in.Messages, msg(101, domain.MessageDirectionIn, strings.Repeat("a", 1<<20), baseTime))

	_, err := client.AnalyzeChat(context.Background(), in)
	assertErrClass(t, err, errClass{unavailable: true})
	if server.calls.Load() != 0 {
		t.Error("sent a provider request after exceeding the pseudonymisation limit")
	}
}

func TestAnalyzeChat_PseudonymisationCapsAggregateRawInput(t *testing.T) {
	server := newStubServer(t, respondWith(http.StatusOK, "", nil))
	client := newTestClient(t, server.srv.URL, testTimeout, testMaxChars)
	in := usecase.AnalyzeChatInput{
		Messages: []domain.Message{
			msg(1, domain.MessageDirectionIn, strings.Repeat("x", 1<<20), baseTime),
		},
		Previous: &domain.ChatSummary{Topic: strings.Repeat("x", (1<<20)+1)},
	}

	_, err := client.AnalyzeChat(context.Background(), in)
	assertErrClass(t, err, errClass{unavailable: true})
	if server.calls.Load() != 0 {
		t.Error("sent a provider request after exceeding the raw input limit")
	}
}
