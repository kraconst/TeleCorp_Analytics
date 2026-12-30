package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

type sentAssistantRequest struct {
	Messages []assistantMessage `json:"messages"`
}

// scriptedSession поднимает провайдера, который на шаге i отвечает JSON-объектом message из steps[i].
func scriptedSession(t *testing.T, steps ...func(body string, sent []assistantMessage) map[string]any) *AssistantSession {
	t.Helper()
	step := 0
	server := newStubServer(t, func(http.ResponseWriter, *http.Request) {})
	server.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw json.RawMessage
		var sent sentAssistantRequest
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil || json.Unmarshal(raw, &sent) != nil || step >= len(steps) {
			t.Errorf("unexpected provider request %d: %v", step, err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		message := steps[step](string(raw), sent.Messages)
		step++
		respondWith(http.StatusOK, replyBody(t, message), nil)(w, r)
	})
	return newTestSession(t, newTestClient(t, server.srv.URL, testTimeout, testMaxChars))
}

func newTestSession(t *testing.T, client *Client) *AssistantSession {
	t.Helper()
	session, err := client.NewAssistantSession()
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func replyBody(t *testing.T, message map[string]any) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": message}}})
	if err != nil {
		t.Errorf("encode reply: %v", err)
	}
	return string(body)
}

func textReply(content string) map[string]any {
	return map[string]any{"role": "assistant", "content": content}
}

func toolCallReply(id, name, arguments string) map[string]any {
	return map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
		"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": arguments},
	}}}
}

func userMessage(text string) domain.AssistantMessage {
	return domain.AssistantMessage{Role: domain.AssistantRoleUser, Content: text}
}

func toolMessage(id, content string) domain.AssistantMessage {
	return domain.AssistantMessage{Role: domain.AssistantRoleTool, ToolCallID: id, Content: content}
}

func mustChat(t *testing.T, session *AssistantSession, messages ...domain.AssistantMessage) domain.AssistantReply {
	t.Helper()
	reply, err := session.ChatWithTools(context.Background(), messages, nil)
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

// maskOnly возвращает сообщения в том виде, в котором они ушли бы провайдеру.
func maskOnly(t *testing.T, sensitive []string, messages ...domain.AssistantMessage) (*AssistantSession, []assistantMessage) {
	t.Helper()
	session := newTestSession(t, newTestClient(t, "http://127.0.0.1:9", testTimeout, testMaxChars))
	session.RegisterSensitive(sensitive)
	masked, err := session.maskMessages(context.Background(), messages)
	if err != nil {
		t.Fatal(err)
	}
	return session, masked
}

func TestChatWithTools_WireFormat(t *testing.T) {
	server := newStubServer(t, respondWith(http.StatusOK, replyBody(t, toolCallReply("call_1", "search_chats", `{"limit":5}`)), nil))
	session := newTestSession(t, newTestClient(t, server.srv.URL, testTimeout, testMaxChars))
	messages := []domain.AssistantMessage{
		{Role: domain.AssistantRoleSystem, Content: "Правила. Договор № 42"},
		userMessage("Кто ждёт ответа?"),
		{Role: domain.AssistantRoleAssistant, ToolCalls: []domain.ToolCall{{ID: "call_0", Name: "list_alerts"}}},
		toolMessage("call_0", `{"alerts":[]}`),
	}
	tools := []domain.ToolSpec{{Name: "search_chats", Description: "Поиск", InputSchema: json.RawMessage(`{"type":"object"}`)}}

	reply, err := session.ChatWithTools(context.Background(), messages, tools)
	if err != nil {
		t.Fatal(err)
	}
	want := domain.AssistantReply{ToolCalls: []domain.ToolCall{{ID: "call_1", Name: "search_chats", Arguments: `{"limit":5}`}}}
	if !reflect.DeepEqual(reply, want) {
		t.Errorf("reply = %+v, want %+v", reply, want)
	}

	request := server.lastRequest(t)
	if request.Method != http.MethodPost || request.Path != chatCompletionsPath || request.Authorization != "Bearer "+testAPIKey {
		t.Errorf("unexpected request %s %s", request.Method, request.Path)
	}
	var got, expected any
	const body = `{"model":"test-model","temperature":0.2,"tool_choice":"auto",
		"tools":[{"type":"function","function":{"name":"search_chats","description":"Поиск","parameters":{"type":"object"}}}],
		"messages":[
			{"role":"system","content":"Правила. Договор № 42"},
			{"role":"user","content":"Кто ждёт ответа?"},
			{"role":"assistant","content":null,"tool_calls":[{"id":"call_0","type":"function","function":{"name":"list_alerts","arguments":""}}]},
			{"role":"tool","content":"{\"alerts\":[]}","tool_call_id":"call_0"}]}`
	if err := errors.Join(json.Unmarshal(request.Body, &got), json.Unmarshal([]byte(body), &expected)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Errorf("request body = %s", request.Body)
	}

	if _, err := session.ChatWithTools(context.Background(), messages, nil); err != nil {
		t.Fatal(err)
	}
	if sent := decodeJSONObject(t, server.lastRequest(t).Body); sent["tools"] != nil || sent["tool_choice"] != nil {
		t.Errorf("tools sent for the final step: %v", sent)
	}
}

func TestChatWithTools_OneDictionaryAcrossSteps(t *testing.T) {
	const (
		name     = `Иван "Ёж" Петров`
		username = "ivan_petrov"
		email    = "lead@example.invalid"
		question = "Что с заявкой от " + email + "?\nОтвет нужен Петров и @" + username
	)
	secrets := []string{"Иван", "Ёж", "Петров", username, email}
	noSecrets := func(body string) {
		t.Helper()
		for _, secret := range secrets {
			if strings.Contains(body, secret) {
				t.Errorf("%q leaked in %s", secret, body)
			}
		}
	}
	var emailToken, nameToken string
	session := scriptedSession(t,
		func(body string, sent []assistantMessage) map[string]any {
			emailToken = pseudonymToken.FindString(*sent[0].Content)
			if strings.Contains(body, email) {
				t.Error("email leaked at the first step")
			}
			return toolCallReply("c1", "search_chats", `{"query":"`+emailToken+`","limit":3}`)
		},
		func(body string, sent []assistantMessage) map[string]any {
			noSecrets(body)
			if !strings.Contains(*sent[0].Content, emailToken+"?\n") {
				t.Errorf("token changed or the line break was lost: %s", *sent[0].Content)
			}
			if got := sent[1].ToolCalls[0].Function.Arguments; got != `{"query":"`+emailToken+`","limit":3}` {
				t.Errorf("arguments = %s", got)
			}
			var result struct {
				ContactName string `json:"contact_name"`
			}
			if err := json.Unmarshal([]byte(*sent[2].Content), &result); err != nil {
				t.Errorf("tool result is not JSON: %v", err)
			}
			nameToken = result.ContactName
			if pseudonymToken.FindString(nameToken) != nameToken {
				t.Errorf("name is not a single token: %q", nameToken)
			}
			// Модель просклоняла имя: после восстановления оно не совпадает с известным.
			reply := toolCallReply("c2", "search_messages", `{"query":"`+nameToken+`у \"срочно\""}`)
			reply["content"] = "Ищу " + nameToken + "у"
			return reply
		},
		func(body string, sent []assistantMessage) map[string]any {
			noSecrets(body)
			if *sent[3].Content != "Ищу "+nameToken+"у" || sent[3].ToolCalls[0].Function.Arguments != `{"query":"`+nameToken+`у \"срочно\""}` {
				t.Errorf("model reply was not sent back with its tokens: %+v", sent[3])
			}
			return textReply("Ждёт " + nameToken + ", почта " + emailToken + ", " + examplePseudonym)
		},
	)

	messages := []domain.AssistantMessage{userMessage(question)}
	first := mustChat(t, session, messages...)
	if want := `{"query":"` + email + `","limit":3}`; first.ToolCalls[0].Arguments != want {
		t.Fatalf("restored arguments = %s", first.ToolCalls[0].Arguments)
	}

	content, err := json.Marshal(map[string]any{"contact_name": name, "contact_username": username, "chat_id": 101})
	if err != nil {
		t.Fatal(err)
	}
	session.RegisterSensitive([]string{name, `Иван \"Ёж\" Петров`, username})
	messages = append(messages,
		domain.AssistantMessage{Role: domain.AssistantRoleAssistant, Content: first.Content, ToolCalls: first.ToolCalls},
		toolMessage("c1", string(content)))
	second := mustChat(t, session, messages...)
	var args struct{ Query string }
	if err := json.Unmarshal([]byte(second.ToolCalls[0].Arguments), &args); err != nil || args.Query != name+`у "срочно"` {
		t.Fatalf("restored arguments = %s, error %v", second.ToolCalls[0].Arguments, err)
	}
	if second.Content != "Ищу "+name+"у" {
		t.Errorf("restored content = %q", second.Content)
	}

	messages = append(messages,
		domain.AssistantMessage{Role: domain.AssistantRoleAssistant, Content: second.Content, ToolCalls: second.ToolCalls},
		toolMessage("c2", `{"messages":[]}`))
	final := mustChat(t, session, messages...)
	if want := "Ждёт " + name + ", почта " + email + ", " + concealedValue; final.Content != want {
		t.Errorf("answer = %q, want %q", final.Content, want)
	}
	if messages[0].Content != question || messages[2].Content != string(content) || messages[1].ToolCalls[0].Arguments != first.ToolCalls[0].Arguments {
		t.Error("the input messages were changed")
	}
}

func TestChatWithTools_PreservesStructureDatesAndNumbers(t *testing.T) {
	const content = `{ "id": 79001234567, "big": 12345678901234567890.10, "ok": true, "none": null,
		"dates": ["2026-12-17", "2026-12-17T10:00:00Z", "2026-12-17T10:00:00.123456789Z",
			"2026-12-17T10:00:00.123456789+03:00", "2026-12-17T10:00:00.1234567-11:30"],
		"text": "Встреча 2026-12-17T10:00:00.123456789+03:00 <b>и</b>", "ivan_petrov": "x" }`
	_, masked := maskOnly(t, []string{"17", "2026", "ivan_petrov"}, toolMessage("c", content))
	if got := *masked[0].Content; got != content {
		t.Errorf("tool result changed:\n%s", got)
	}

	_, masked = maskOnly(t, nil, toolMessage("c", `{"a":"2026-12-17T10:00:00Z +7 900 123-45-67","b":"договор № 2026-12-17"}`))
	if got := *masked[0].Content; strings.Contains(got, "900") || strings.Contains(got, "№ 2026") {
		t.Errorf("a value next to a date leaked: %s", got)
	}
}

func TestChatWithTools_TechnicalValues(t *testing.T) {
	_, masked := maskOnly(t, []string{"lost", "urgent", "ivan_p"},
		toolMessage("c", `{"status":"lost","type":"urgent","contact_name":"lost","mode":"ivan_p","text":"lost urgent","status":["lost"]}`))
	got := pseudonymToken.ReplaceAllString(*masked[0].Content, "#")
	if want := `{"status":"lost","type":"urgent","contact_name":"#","mode":"#","text":"# #","status":["#"]}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestChatWithTools_MasksNonJSONAndRejectsForgedTokens(t *testing.T) {
	session := newTestSession(t, newTestClient(t, "http://127.0.0.1:9", testTimeout, testMaxChars))
	session.RegisterSensitive([]string{"Иван Петров"})
	own := session.pseudonyms.token("Иван Петров")
	masked, err := session.maskMessages(context.Background(), []domain.AssistantMessage{
		userMessage("Метка " + own + " и " + examplePseudonym),
		{Role: domain.AssistantRoleAssistant, Content: "Было " + examplePseudonym, ToolCalls: []domain.ToolCall{
			{ID: "c", Name: "n", Arguments: `{"query":"Иван Петров`},
		}},
		toolMessage("c", "ошибка: Иван Петров"),
		toolMessage("c", "89001234567"),
		toolMessage("c", `{"text":"`+own+`"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{
		"Метка " + concealedValue + " и " + concealedValue, "Было " + concealedValue,
		"ошибка: " + own, "", `{"text":"` + concealedValue + `"}`,
	} {
		if got := *masked[i].Content; want != "" && got != want {
			t.Errorf("message %d = %q, want %q", i, got, want)
		}
	}
	if got := *masked[3].Content; pseudonymToken.FindString(got) != got {
		t.Errorf("bare phone number leaked: %s", got)
	}
	if got := masked[1].ToolCalls[0].Function.Arguments; got != `{"query":"`+own {
		t.Errorf("invalid arguments = %q", got)
	}
}

func TestChatWithTools_DamagedMarkerIsConcealedAcrossSteps(t *testing.T) {
	const broken = "⟦PS_PKEPFHAHKOPJGAMNPODAAEM_000001⟧"
	const email = "lead@example.invalid"
	var token string
	session := scriptedSession(t,
		func(_ string, sent []assistantMessage) map[string]any {
			token = *sent[0].Content
			reply := toolCallReply("c", "search_messages", `{"query":"`+broken+` / `+token+`"}`)
			reply["content"] = broken + " / " + token
			return reply
		},
		func(body string, sent []assistantMessage) map[string]any {
			if strings.Contains(body, email) || strings.Contains(body, broken) {
				t.Error("replay exposed an original value or a damaged marker")
			}
			want := concealedValue + " / " + token
			if *sent[1].Content != want || sent[1].ToolCalls[0].Function.Arguments != `{"query":"`+want+`"}` {
				t.Error("replay must keep the valid marker and conceal the damaged one")
			}
			return textReply(broken + " / " + token)
		},
	)
	question := userMessage(email)
	first := mustChat(t, session, question)
	want := concealedValue + " / " + email
	if first.Content != want || first.ToolCalls[0].Arguments != `{"query":"`+want+`"}` {
		t.Fatal("wrong restoration in assistant text or tool arguments")
	}
	second := mustChat(t, session, question, domain.AssistantMessage{
		Role: domain.AssistantRoleAssistant, Content: first.Content, ToolCalls: first.ToolCalls,
	}, toolMessage("c", "{}"))
	if second.Content != want {
		t.Errorf("final answer = %q", second.Content)
	}
}

func TestChatWithTools_InvalidArgumentsAreReturnedAsText(t *testing.T) {
	session := scriptedSession(t, func(_ string, sent []assistantMessage) map[string]any {
		return toolCallReply("c", "n", `{"query":"`+*sent[0].Content+` `+examplePseudonym)
	})
	reply := mustChat(t, session, userMessage("lead@example.invalid"))
	if want := `{"query":"lead@example.invalid ` + concealedValue; reply.ToolCalls[0].Arguments != want {
		t.Errorf("arguments = %q, want %q", reply.ToolCalls[0].Arguments, want)
	}
}

func TestRegisterSensitive(t *testing.T) {
	const text = "Иван Петров, Петров, Ян, Иванова, я, 2024, ivan_p, ivan_p2"
	session, masked := maskOnly(t, []string{"", " ", "я", "Ян Иван Петров 2024", " Иван Петров ", "Иван Петров", "ivan_p"}, userMessage(text))
	got := session.pseudonyms.restore(*masked[0].Content)
	if got != text {
		t.Errorf("restored text = %q", got)
	}
	if got := pseudonymToken.ReplaceAllString(*masked[0].Content, "#"); got != "#, #, Ян, Иванова, я, 2024, #, ivan_p2" {
		t.Errorf("masked text = %q", got)
	}
}

type assistantRecognizer func(context.Context, []string) ([][]Entity, error)

func (r assistantRecognizer) Recognize(ctx context.Context, texts []string) ([][]Entity, error) {
	return r(ctx, texts)
}

func TestChatWithTools_TypedNERHandlesToolJSONAndReplay(t *testing.T) {
	const question = "🏁 Ася"
	const org = `Кит "Мир"`
	var person string
	session := scriptedSession(t,
		func(body string, sent []assistantMessage) map[string]any {
			person = pseudonymToken.FindString(*sent[0].Content)
			if strings.Contains(body, "Ася") || !strings.HasPrefix(person, "[PERSON_") {
				t.Error("missing person marker")
			}
			return toolCallReply("c", "search_chats", `{"query":"`+person+` и Тула"}`)
		},
		func(body string, sent []assistantMessage) map[string]any {
			for _, value := range []string{"Ася", "Тула", "Кит"} {
				if strings.Contains(body, value) {
					t.Errorf("provider received %q", value)
				}
			}
			if len(sent) != 4 || !strings.Contains(*sent[0].Content, organizationInstructions) {
				t.Error("expected organization instructions")
				return textReply("error")
			}
			args := sent[2].ToolCalls[0].Function.Arguments
			if !json.Valid([]byte(args)) || !strings.Contains(args, person+" и [LOCATION_") {
				t.Errorf("unexpected tool arguments %q", args)
			}
			var data struct{ Org, Status string }
			if err := json.Unmarshal([]byte(*sent[3].Content), &data); err != nil || data.Status != "lost" || !strings.HasPrefix(data.Org, "[ORG_") {
				t.Error("expected masked organization and unchanged status")
			}
			return textReply(person + " / " + data.Org)
		},
	)
	calls := 0
	session.client.SetRecognizer(assistantRecognizer(func(_ context.Context, texts []string) ([][]Entity, error) {
		calls++
		want := []string{question}
		if calls == 2 {
			want = append(want, " и Тула", org)
		}
		if !reflect.DeepEqual(texts, want) {
			t.Fatalf("recognizer call %d: got %q, want %q", calls, texts, want)
		}
		out := make([][]Entity, len(texts))
		out[0] = []Entity{{Start: len("🏁 "), End: len(question), Kind: "PERSON"}}
		if calls == 2 {
			out[1] = []Entity{{Start: len(" и "), End: len(texts[1]), Kind: "LOCATION"}}
			out[2] = []Entity{{Start: 0, End: len(org), Kind: "ORG"}}
		}
		return out, nil
	}))
	first := mustChat(t, session, userMessage(question))
	if got := first.ToolCalls[0].Arguments; got != `{"query":"Ася и Тула"}` {
		t.Fatalf("restored arguments %q", got)
	}
	second := mustChat(t, session, userMessage(question), domain.AssistantMessage{
		Role: domain.AssistantRoleAssistant, ToolCalls: first.ToolCalls,
	}, toolMessage("c", `{"org":"Кит \"Мир\"","status":"lost"}`))
	if calls != 2 || second.Content != "Ася / "+org {
		t.Errorf("NER calls %d, restored reply %q", calls, second.Content)
	}
}

func TestChatWithTools_RecognizerFailureBlocksProvider(t *testing.T) {
	server := newStubServer(t, respondWith(http.StatusOK, replyBody(t, textReply("ok")), nil))
	client := newTestClient(t, server.srv.URL, testTimeout, testMaxChars)
	client.SetRecognizer(assistantRecognizer(func(context.Context, []string) ([][]Entity, error) {
		return nil, errors.New("untrusted NER error with personal data")
	}))
	session := newTestSession(t, client)
	_, err := session.ChatWithTools(context.Background(), []domain.AssistantMessage{
		userMessage("Кто клиент?"), toolMessage("c", `{"text":"Ася"}`),
	}, nil)
	if !errors.Is(err, domain.ErrUnavailable) || strings.Contains(err.Error(), "personal data") || server.calls.Load() != 0 {
		t.Fatalf("provider requests %d, err %v", server.calls.Load(), err)
	}
}

func TestChatWithTools_PseudonymisationLimitDoesNotCallProvider(t *testing.T) {
	server := newStubServer(t, respondWith(http.StatusOK, replyBody(t, textReply("ok")), nil))
	client := newTestClient(t, server.srv.URL, testTimeout, testMaxChars)
	var phrases []string
	for i := range 100 {
		phrases = append(phrases, fmt.Sprintf("a %d", i))
	}
	for name, size := range map[string]int{"input": maxPseudonymisationInputBytes + 1, "scan": 1 << 20} {
		t.Run(name, func(t *testing.T) {
			session := newTestSession(t, client)
			session.RegisterSensitive(phrases)
			_, err := session.ChatWithTools(context.Background(), []domain.AssistantMessage{userMessage(strings.Repeat("x", size))}, nil)
			assertErrClass(t, err, errClass{unavailable: true})
		})
	}
	if server.calls.Load() != 0 {
		t.Error("provider was called")
	}
}

func TestChatWithTools_InvalidMessages(t *testing.T) {
	session := newTestSession(t, newTestClient(t, "http://127.0.0.1:9", testTimeout, testMaxChars))
	for name, messages := range map[string][]domain.AssistantMessage{
		"empty":                nil,
		"unknown role":         {{Role: "developer", Content: "x"}},
		"tool without call id": {{Role: domain.AssistantRoleTool, Content: "x"}},
		"user with tool calls": {{Role: domain.AssistantRoleUser, ToolCalls: []domain.ToolCall{{ID: "c"}}}},
	} {
		if _, err := session.ChatWithTools(context.Background(), messages, nil); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
}

func TestChatWithTools_ToolCallIDsAndNames(t *testing.T) {
	call := func(id, name string) map[string]any {
		return map[string]any{"id": id, "function": map[string]any{"name": name, "arguments": "{}"}}
	}
	session := scriptedSession(t, func(string, []assistantMessage) map[string]any {
		return map[string]any{"tool_calls": []any{
			call("", "a"), call("x", "functions.b"), call("x", strings.Repeat("c", 100)), map[string]any{"function": map[string]any{"name": "d"}},
		}}
	})
	want := []domain.ToolCall{
		{ID: "call_auto_1", Name: "a", Arguments: "{}"},
		{ID: "x", Name: "functions_b", Arguments: "{}"},
		{ID: "call_auto_2", Name: strings.Repeat("c", 64), Arguments: "{}"},
		{ID: "call_auto_3", Name: "d"},
	}
	if got := mustChat(t, session, userMessage("x")).ToolCalls; !reflect.DeepEqual(got, want) {
		t.Errorf("tool calls = %+v", got)
	}
}

func TestChatWithTools_InvalidReplyIsBadGateway(t *testing.T) {
	tooMany := make([]any, maxReplyToolCalls+1)
	for i := range tooMany {
		tooMany[i] = map[string]any{"id": fmt.Sprint(i), "function": map[string]any{"name": "n", "arguments": "{}"}}
	}
	for name, body := range map[string]string{
		"not JSON":            providerMarker,
		"no choices":          `{"choices":[]}`,
		"null content":        `{"choices":[{"message":{"content":null}}]}`,
		"blank content":       replyBody(t, textReply(" \n")),
		"call without a name": replyBody(t, toolCallReply("c", " ", providerMarker)),
		"too many calls":      replyBody(t, map[string]any{"tool_calls": tooMany}),
	} {
		t.Run(name, func(t *testing.T) {
			server := newStubServer(t, respondWith(http.StatusOK, body, nil))
			session := newTestSession(t, newTestClient(t, server.srv.URL, testTimeout, testMaxChars))
			_, err := session.ChatWithTools(context.Background(), []domain.AssistantMessage{userMessage("x")}, nil)
			assertErrClass(t, err, errClass{badGateway: true})
			assertNoLeak(t, err)
		})
	}
}

func TestChatWithTools_ProviderStatuses(t *testing.T) {
	const secret = "lead@example.invalid"
	logs := captureLog(t)
	for status, want := range map[int]errClass{
		http.StatusTooManyRequests:    {unavailable: true, retryable: true},
		http.StatusServiceUnavailable: {unavailable: true, retryable: true},
		http.StatusBadRequest:         {badGateway: true},
		http.StatusUnauthorized:       {badGateway: true},
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := newStubServer(t, respondWith(status, providerMarker+testAPIKey, map[string]string{"Retry-After": "7"}))
			session := newTestSession(t, newTestClient(t, server.srv.URL, testTimeout, testMaxChars))
			_, err := session.ChatWithTools(context.Background(), []domain.AssistantMessage{userMessage(secret)}, nil)
			assertErrClass(t, err, want)
			assertNoLeak(t, err)
			if strings.Contains(err.Error(), secret) || pseudonymCandidate.MatchString(err.Error()) {
				t.Errorf("error leaks the message: %v", err)
			}
			var retry interface{ RetryAfter() time.Duration }
			if errors.As(err, &retry) != want.retryable || (want.retryable && retry.RetryAfter() != 7*time.Second) {
				t.Errorf("unexpected Retry-After in %v", err)
			}
		})
	}
	if logs.String() != "" {
		t.Errorf("unexpected log output: %s", logs.String())
	}
}

func TestChatWithTools_TimeoutAndCancellation(t *testing.T) {
	tests := []struct {
		name          string
		clientTimeout time.Duration
		flushHeaders  bool
		newContext    func() (context.Context, context.CancelFunc)
		want, not     error
	}{
		{"client timeout", 50 * time.Millisecond, false, func() (context.Context, context.CancelFunc) {
			return context.WithCancel(context.Background())
		}, context.DeadlineExceeded, context.Canceled},
		{"client timeout while reading", 50 * time.Millisecond, true, func() (context.Context, context.CancelFunc) {
			return context.WithCancel(context.Background())
		}, context.DeadlineExceeded, context.Canceled},
		{"context deadline", testTimeout, false, func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 50*time.Millisecond)
		}, context.DeadlineExceeded, context.Canceled},
		{"canceled in flight", testTimeout, false, func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(50*time.Millisecond, cancel)
			return ctx, cancel
		}, context.Canceled, context.DeadlineExceeded},
		{"canceled before the call", testTimeout, false, func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, cancel
		}, context.Canceled, context.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newBlockingServer(t, tt.flushHeaders)
			client := newTestClient(t, server.srv.URL, tt.clientTimeout, testMaxChars)
			ctx, cancel := tt.newContext()
			defer cancel()
			_, err := newTestSession(t, client).ChatWithTools(ctx, []domain.AssistantMessage{userMessage("x")}, nil)
			assertErrClass(t, err, errClass{unavailable: true})
			if !errors.Is(err, tt.want) || errors.Is(err, tt.not) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

// Контракт AnalyzeChat не изменился: причина таймаута наружу не видна.
func TestAnalyzeChat_TimeoutDoesNotExposeCause(t *testing.T) {
	server := newBlockingServer(t, false)
	_, err := newTestClient(t, server.srv.URL, 50*time.Millisecond, testMaxChars).AnalyzeChat(context.Background(), testInput())
	assertErrClass(t, err, errClass{unavailable: true})
	if errors.Is(err, context.DeadlineExceeded) || err.Error() != domain.ErrUnavailable.Error()+": ai request timed out" {
		t.Errorf("error = %v", err)
	}
}

func TestAssistantSessions_AreIndependent(t *testing.T) {
	var mu sync.Mutex
	seen := make(map[string]int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var sent sentAssistantRequest
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		token := *sent.Messages[0].Content
		mu.Lock()
		seen[token]++
		mu.Unlock()
		respondWith(http.StatusOK, replyBody(t, textReply(token)), nil)(w, r)
	}))
	defer server.Close()
	client := newTestClient(t, server.URL, testTimeout, testMaxChars)

	var wg sync.WaitGroup
	for i := range 16 {
		session := newTestSession(t, client)
		wg.Go(func() {
			name := fmt.Sprintf("Клиент%d Тестов", i)
			session.RegisterSensitive([]string{name})
			for range 3 {
				reply, err := session.ChatWithTools(context.Background(), []domain.AssistantMessage{userMessage(name)}, nil)
				if err != nil || reply.Content != name {
					t.Errorf("session %d: reply %q, error %v", i, reply.Content, err)
				}
			}
		})
	}
	wg.Wait()
	if len(seen) != 16 {
		t.Errorf("got %d distinct tokens, want 16", len(seen))
	}
	for token, count := range seen {
		if pseudonymToken.FindString(token) != token || count != 3 {
			t.Errorf("token %q was sent %d times", token, count)
		}
	}
}
