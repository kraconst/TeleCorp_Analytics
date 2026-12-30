package usecase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

const assistantCompanyID int64 = 7

// assistantLLMRequest — копия одного запроса к фейковой LLM.
type assistantLLMRequest struct {
	messages  []domain.AssistantMessage
	tools     []domain.ToolSpec
	sensitive []string
}

type assistantStep func(ctx context.Context) (domain.AssistantReply, error)

// assistantSessionFake отвечает по сценарию; последний шаг повторяется.
type assistantSessionFake struct {
	steps     []assistantStep
	requests  []assistantLLMRequest
	sensitive []string
}

func (s *assistantSessionFake) RegisterSensitive(values []string) {
	s.sensitive = append(s.sensitive, values...)
}

func (s *assistantSessionFake) ChatWithTools(ctx context.Context, messages []domain.AssistantMessage, tools []domain.ToolSpec) (domain.AssistantReply, error) {
	s.requests = append(s.requests, assistantLLMRequest{
		messages: slices.Clone(messages), tools: tools, sensitive: slices.Clone(s.sensitive),
	})
	return s.steps[min(len(s.requests), len(s.steps))-1](ctx)
}

func (s *assistantSessionFake) factory() (AssistantLLMSession, error) { return s, nil }

// toolMessages возвращает сообщения роли tool из последнего запроса.
func (s *assistantSessionFake) toolMessages() []domain.AssistantMessage {
	return slices.DeleteFunc(slices.Clone(s.requests[len(s.requests)-1].messages), func(m domain.AssistantMessage) bool {
		return m.Role != domain.AssistantRoleTool
	})
}

type assistantToolsFake struct {
	mu     sync.Mutex
	callFn func(ctx context.Context, name, args string) (domain.ToolResult, error)
	args   []string // аргументы выполненных вызовов
	empty  bool
}

func (f *assistantToolsFake) List(context.Context) []domain.ToolSpec {
	if f.empty {
		return []domain.ToolSpec{}
	}
	return []domain.ToolSpec{{Name: "search_chats"}, {Name: "search_messages"}}
}

func (f *assistantToolsFake) Call(ctx context.Context, name string, args json.RawMessage) (domain.ToolResult, error) {
	f.mu.Lock()
	f.args = append(f.args, string(args))
	f.mu.Unlock()
	if f.callFn == nil {
		return assistantChatResult(), nil
	}
	return f.callFn(ctx, name, string(args))
}

func assistantSays(text string) assistantStep {
	return func(context.Context) (domain.AssistantReply, error) {
		return domain.AssistantReply{Content: text}, nil
	}
}

func assistantFails(err error) assistantStep {
	return func(context.Context) (domain.AssistantReply, error) { return domain.AssistantReply{}, err }
}

// assistantSearches запрашивает search_chats по одному разу на каждый id вызова.
func assistantSearches(ids ...string) assistantStep {
	var reply domain.AssistantReply
	for _, id := range ids {
		reply.ToolCalls = append(reply.ToolCalls, domain.ToolCall{ID: id, Name: "search_chats", Arguments: `{}`})
	}
	return func(context.Context) (domain.AssistantReply, error) { return reply, nil }
}

func assistantChatResult(chats ...domain.ToolChat) domain.ToolResult {
	return domain.ToolResult{Content: json.RawMessage(`{"items":[]}`), Chats: chats}
}

// assistantNamesFake запоминает тексты, в которых искали имена.
type assistantNamesFake struct {
	mu    sync.Mutex
	texts []string
	find  func(ctx context.Context) ([]string, error)
}

func (f *assistantNamesFake) FindNamesInText(ctx context.Context, companyID int64, text string) ([]string, error) {
	f.mu.Lock()
	f.texts = append(f.texts, fmt.Sprint(companyID, ":", text))
	f.mu.Unlock()
	if f.find == nil {
		return []string{}, nil
	}
	return f.find(ctx)
}

// newTestAssistant создаёт usecase, в котором поиск имён подключён, но ничего не находит.
func newTestAssistant(tools AssistantTools, sessions AssistantSessionFactory, opts AssistantOptions) *AssistantUsecase {
	uc := NewAssistantUsecase(tools, sessions, opts)
	uc.SetContactNames(&assistantNamesFake{})
	return uc
}

func assistantAsk(ctx context.Context, tools AssistantTools, session *assistantSessionFake, opts AssistantOptions) (domain.AssistantAnswer, error) {
	return newTestAssistant(tools, session.factory, opts).
		Query(ctx, assistantCompanyID, domain.AssistantQuery{Question: "Кто просил скидку?"})
}

type assistantRetryErr struct{ after time.Duration }

func (assistantRetryErr) Error() string               { return "status 429" }
func (e assistantRetryErr) RetryAfter() time.Duration { return e.after }
func (assistantRetryErr) Unwrap() []error {
	return []error{domain.ErrUnavailable, ErrAIRetryable}
}

func TestAssistantQueryHappyPath(t *testing.T) {
	// Пробелы, порядок ключей и невалидный JSON должны вернуться в messages без изменений.
	first := domain.AssistantReply{
		Content: "  Ищу…\n",
		ToolCalls: []domain.ToolCall{
			{ID: "a", Name: "search_chats", Arguments: "{ \"query\" : \"скидка\" }\n"},
			{ID: "b", Name: "search_messages", Arguments: `{"b":1, "a":`},
		},
	}
	session := &assistantSessionFake{steps: []assistantStep{
		func(context.Context) (domain.AssistantReply, error) { return first, nil },
		assistantSays(" Скидку просила Анна. \n"),
	}}
	tools := &assistantToolsFake{callFn: func(ctx context.Context, name, _ string) (domain.ToolResult, error) {
		if companyID, ok := domain.CompanyScopeFrom(ctx); !ok || companyID != assistantCompanyID {
			t.Errorf("company scope = %d, %v", companyID, ok)
		}
		if source, _ := domain.AccessSourceFrom(ctx); source != domain.AccessSourceAssistant {
			t.Errorf("access source = %q", source)
		}
		if name == "search_chats" {
			return domain.ToolResult{
				Content:         json.RawMessage(`{"name":"Анна"}`),
				Chats:           []domain.ToolChat{{ID: 5, ContactName: "Анна", Status: domain.ChatStatusNegotiation, Reason: "Скидка"}},
				SensitiveValues: []string{"Анна"},
			}, nil
		}
		return domain.ToolResult{Content: json.RawMessage(`{"degraded":true}`), Degraded: true}, nil
	}}
	uc := newTestAssistant(tools, session.factory, AssistantOptions{})
	uc.now = func() time.Time { return time.Date(2026, 3, 1, 1, 0, 0, 0, time.FixedZone("MSK", 3*3600)) }

	got, err := uc.Query(t.Context(), assistantCompanyID, domain.AssistantQuery{
		Question: "  Кто просил скидку?\n",
		History: []domain.AssistantTurn{
			{Role: domain.AssistantRoleUser, Content: "Привет"},
			{Role: domain.AssistantRoleAssistant, Content: "Здравствуйте"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := domain.AssistantAnswer{
		Answer: "Скидку просила Анна.",
		Chats: []domain.AssistantChatCard{{
			ID: 5, ContactName: "Анна", Status: domain.ChatStatusNegotiation, Reason: "Скидка", URL: "/chats?view=split&chat_id=5",
		}},
		ToolsUsed: []string{"search_chats", "search_messages"},
		Degraded:  true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("answer = %+v\nwant %+v", got, want)
	}

	if len(session.requests) != 2 || len(session.requests[0].tools) != 2 {
		t.Fatalf("requests = %+v", session.requests)
	}
	messages := session.requests[1].messages
	wantMessages := []domain.AssistantMessage{
		messages[0],
		{Role: domain.AssistantRoleUser, Content: "Привет"},
		{Role: domain.AssistantRoleAssistant, Content: "Здравствуйте"},
		{Role: domain.AssistantRoleUser, Content: "Кто просил скидку?"},
		{Role: domain.AssistantRoleAssistant, Content: first.Content, ToolCalls: first.ToolCalls},
		{Role: domain.AssistantRoleTool, Content: `{"name":"Анна"}`, ToolCallID: "a"},
		{Role: domain.AssistantRoleTool, Content: `{"degraded":true}`, ToolCallID: "b"},
	}
	if !reflect.DeepEqual(messages, wantMessages) {
		t.Fatalf("messages = %+v", messages)
	}
	system := messages[0]
	if system.Role != domain.AssistantRoleSystem || !strings.Contains(system.Content, "2026-02-28 (UTC)") ||
		strings.Contains(system.Content, "скидку") || strings.Contains(system.Content, "Привет") {
		t.Fatalf("system message = %+v", system)
	}
	if want := []string{first.ToolCalls[0].Arguments, first.ToolCalls[1].Arguments}; !slices.Equal(tools.args, want) {
		t.Fatalf("tool arguments = %q", tools.args)
	}
	if len(session.requests[0].sensitive) != 0 || !slices.Equal(session.requests[1].sensitive, []string{"Анна"}) {
		t.Fatalf("sensitive values must be registered before the next request: %+v", session.requests)
	}
}

func TestAssistantQueryStepLimit(t *testing.T) {
	const maxSteps = 3
	tools := &assistantToolsFake{callFn: func(context.Context, string, string) (domain.ToolResult, error) {
		result := assistantChatResult(
			domain.ToolChat{ID: 5, ContactName: "Анна", Reason: "Просила скидку"}, domain.ToolChat{ID: 6, ContactName: "Пётр"})
		result.Degraded = true
		return result, nil
	}}
	const fallback = "Не удалось подготовить полный ответ. Найденные чаты:\n1. Анна: Просила скидку\n2. Пётр" +
		"\nПоиск сообщений работал в резервном режиме и мог найти не всё."
	again := assistantSearches("a")
	for name, tc := range map[string]struct {
		final assistantStep
		want  string
	}{
		"final text":       {assistantSays("Итог"), "Итог"},
		"blank final":      {assistantSays(" \n"), fallback},
		"tool calls again": {again, fallback},
		"text with tool calls": {func(context.Context) (domain.AssistantReply, error) {
			return domain.AssistantReply{Content: "Сейчас поищу", ToolCalls: []domain.ToolCall{{ID: "z", Name: "search_chats"}}}, nil
		}, fallback},
		// Реальный адаптер сообщает о пустом ответе ошибкой ErrBadGateway.
		"empty reply error": {assistantFails(fmt.Errorf("%w: empty", domain.ErrBadGateway)), fallback},
	} {
		t.Run(name, func(t *testing.T) {
			session := &assistantSessionFake{steps: []assistantStep{again, again, again, tc.final}}
			got, err := assistantAsk(t.Context(), tools, session, AssistantOptions{MaxSteps: maxSteps})
			if err != nil || got.Answer != tc.want || len(got.Chats) != 2 {
				t.Fatalf("answer = %+v, err = %v", got, err)
			}
			if len(session.requests) != maxSteps+1 {
				t.Fatalf("%d requests, want %d", len(session.requests), maxSteps+1)
			}
			for i, request := range session.requests {
				final := i == maxSteps
				if (len(request.tools) == 0) != final ||
					strings.Contains(request.messages[0].Content, assistantFinalInstruction) != final {
					t.Fatalf("request %d: tools = %v, system = %q", i, request.tools, request.messages[0].Content)
				}
			}
		})
	}

	t.Run("provider outage is still an error", func(t *testing.T) {
		session := &assistantSessionFake{steps: []assistantStep{again, assistantFails(domain.ErrUnavailable)}}
		if _, err := assistantAsk(t.Context(), tools, session, AssistantOptions{MaxSteps: 1}); !errors.Is(err, domain.ErrBadGateway) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("fallback without cards", func(t *testing.T) {
		session := &assistantSessionFake{steps: []assistantStep{again}}
		got, err := assistantAsk(t.Context(), &assistantToolsFake{}, session, AssistantOptions{MaxSteps: 1})
		if err != nil || !strings.HasPrefix(got.Answer, "Не удалось подготовить ответ") || got.Chats == nil {
			t.Fatalf("answer = %+v, err = %v", got, err)
		}
	})
}

// Адаптер LLM сообщает о пустом ответе ошибкой ErrBadGateway. Собранные данные при этом не теряются.
func TestAssistantQueryBadGatewayAfterTools(t *testing.T) {
	empty := assistantFails(fmt.Errorf("%w: ai response has neither content nor tool calls", domain.ErrBadGateway))
	search := assistantSearches("a")
	for name, tc := range map[string]struct {
		steps    []assistantStep
		requests int
		want     string // пусто — ожидается ошибка
		err      error
	}{
		"then text":               {[]assistantStep{search, empty, assistantSays("Итог")}, 3, "Итог", nil},
		"twice":                   {[]assistantStep{search, empty, empty}, 3, "Не удалось подготовить полный ответ. Найденные чаты:\n1. Анна", nil},
		"then provider outage":    {[]assistantStep{search, empty, assistantFails(domain.ErrUnavailable)}, 3, "", domain.ErrBadGateway},
		"first step":              {[]assistantStep{empty, assistantSays("Итог")}, 1, "", domain.ErrBadGateway},
		"outage after tools":      {[]assistantStep{search, assistantFails(domain.ErrUnavailable), assistantSays("Итог")}, 2, "", domain.ErrBadGateway},
		"LLM timeout after tools": {[]assistantStep{search, assistantFails(context.DeadlineExceeded), assistantSays("Итог")}, 2, "", context.DeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			tools := &assistantToolsFake{callFn: func(context.Context, string, string) (domain.ToolResult, error) {
				return assistantChatResult(domain.ToolChat{ID: 5, ContactName: "Анна"}), nil
			}}
			session := &assistantSessionFake{steps: tc.steps}
			got, err := assistantAsk(t.Context(), tools, session, AssistantOptions{})
			if len(session.requests) != tc.requests {
				t.Fatalf("%d requests, want %d", len(session.requests), tc.requests)
			}
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("err = %v, want %v", err, tc.err)
				}
				return
			}
			if err != nil || got.Answer != tc.want || len(got.Chats) != 1 || got.Chats[0].ID != 5 {
				t.Fatalf("answer = %+v, err = %v", got, err)
			}
			last := session.requests[2]
			if len(last.tools) != 0 || !strings.Contains(last.messages[0].Content, assistantFinalInstruction) {
				t.Fatalf("the final request must have no tools: %+v", last)
			}
		})
	}
}

func TestAssistantQueryHidesKnownNames(t *testing.T) {
	names := &assistantNamesFake{find: func(context.Context) ([]string, error) { return []string{"Анна", "Борис"}, nil }}
	session := &assistantSessionFake{steps: []assistantStep{assistantSays("Итог")}}
	uc := NewAssistantUsecase(&assistantToolsFake{}, session.factory, AssistantOptions{MaxHistoryMessages: 2})
	uc.SetContactNames(names)
	_, err := uc.Query(t.Context(), assistantCompanyID, domain.AssistantQuery{
		Question: " Что просил Борис? ",
		History: []domain.AssistantTurn{
			{Role: domain.AssistantRoleUser, Content: "отброшенная реплика"},
			{Role: domain.AssistantRoleUser, Content: "Кто ждёт?"},
			{Role: domain.AssistantRoleAssistant, Content: "Ждёт Анна"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"7:Кто ждёт?\nЖдёт Анна\nЧто просил Борис?"}; !slices.Equal(names.texts, want) {
		t.Fatalf("names were searched in %q, want %q", names.texts, want)
	}
	if got := session.requests[0].sensitive; !slices.Equal(got, []string{"Анна", "Борис"}) {
		t.Fatalf("sensitive values before the first request = %q", got)
	}
}

func TestAssistantQueryNameLookupFails(t *testing.T) {
	sentinels := []error{domain.ErrForbidden, context.DeadlineExceeded, context.Canceled, domain.ErrUnavailable,
		domain.ErrBadGateway, domain.ErrValidation, domain.ErrNotFound}
	for name, tc := range map[string]struct {
		err  error
		want error // nil — внутренняя ошибка без доменного класса
	}{
		"internal":    {errors.New("db is down"), nil},
		"unavailable": {fmt.Errorf("%w: db is down", domain.ErrUnavailable), nil},
		"validation":  {domain.ErrValidation, nil},
		"forbidden":   {fmt.Errorf("%w: manager", domain.ErrForbidden), domain.ErrForbidden},
		"timeout":     {fmt.Errorf("query: %w", context.DeadlineExceeded), context.DeadlineExceeded},
		"canceled":    {fmt.Errorf("query: %w", context.Canceled), context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			session := &assistantSessionFake{steps: []assistantStep{assistantSays("Итог")}}
			uc := NewAssistantUsecase(&assistantToolsFake{}, session.factory, AssistantOptions{})
			uc.SetContactNames(&assistantNamesFake{find: func(context.Context) ([]string, error) { return []string{"Анна"}, tc.err }})
			_, err := uc.Query(t.Context(), assistantCompanyID, domain.AssistantQuery{Question: "Что просила Анна?"})
			if err == nil || len(session.requests) != 0 || strings.Contains(err.Error(), "Анна") {
				t.Fatalf("err = %v, %d requests", err, len(session.requests))
			}
			for _, sentinel := range sentinels {
				if got := errors.Is(err, sentinel); got != (sentinel == tc.want) {
					t.Errorf("errors.Is(%v, %v) = %v", err, sentinel, got)
				}
			}
		})
	}

	// Запрос не уходит к LLM и тогда, когда поиск не заметил истёкший дедлайн.
	t.Run("deadline during lookup", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			session := &assistantSessionFake{steps: []assistantStep{assistantSays("Итог")}}
			uc := NewAssistantUsecase(&assistantToolsFake{}, session.factory, AssistantOptions{Timeout: time.Second})
			uc.SetContactNames(&assistantNamesFake{find: func(ctx context.Context) ([]string, error) {
				<-ctx.Done()
				return nil, nil
			}})
			_, err := uc.Query(t.Context(), assistantCompanyID, domain.AssistantQuery{Question: "а"})
			if !errors.Is(err, context.DeadlineExceeded) || len(session.requests) != 0 {
				t.Fatalf("err = %v, %d requests", err, len(session.requests))
			}
		})
	})
}

func TestAssistantQueryWithoutNameLookup(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	for name, set := range map[string]func(*AssistantUsecase){
		"not set":   func(*AssistantUsecase) {},
		"nil":       func(uc *AssistantUsecase) { uc.SetContactNames(nil) },
		"typed nil": func(uc *AssistantUsecase) { uc.SetContactNames((*assistantNamesFake)(nil)) },
	} {
		t.Run(name, func(t *testing.T) {
			logs.Reset()
			session := &assistantSessionFake{steps: []assistantStep{assistantSays("Итог")}}
			uc := NewAssistantUsecase(&assistantToolsFake{}, session.factory, AssistantOptions{})
			set(uc)
			_, err := uc.Query(t.Context(), assistantCompanyID, domain.AssistantQuery{Question: "Что просила Анна?"})
			if !errors.Is(err, domain.ErrUnavailable) || len(session.requests) != 0 {
				t.Fatalf("err = %v, %d requests", err, len(session.requests))
			}
			if !strings.Contains(logs.String(), "contact name lookup") || strings.Contains(logs.String(), "Анна") {
				t.Fatalf("logs = %q", logs.String())
			}
		})
	}
}

func TestAssistantQueryToolCallLimit(t *testing.T) {
	ids := make([]string, maxAssistantToolCalls+4)
	for i := range ids {
		ids[i] = fmt.Sprint("id", i)
	}
	session := &assistantSessionFake{steps: []assistantStep{assistantSearches(ids...), assistantSays("Итог")}}
	tools := &assistantToolsFake{}
	if _, err := assistantAsk(t.Context(), tools, session, AssistantOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(tools.args) != maxAssistantToolCalls {
		t.Fatalf("%d tool calls, want %d", len(tools.args), maxAssistantToolCalls)
	}
	results := session.toolMessages()
	if len(results) != len(ids) {
		t.Fatalf("%d tool results, want %d", len(results), len(ids))
	}
	for i, result := range results {
		if result.ToolCallID != ids[i] || strings.Contains(result.Content, "limit reached") != (i >= maxAssistantToolCalls) {
			t.Fatalf("result %d = %+v", i, result)
		}
	}
	if len(session.requests) != 2 || session.requests[1].tools != nil {
		t.Fatalf("after the limit the model must be asked without tools: %d requests", len(session.requests))
	}
}

func TestAssistantQueryToolErrors(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	for name, tc := range map[string]struct {
		err    error
		want   string
		logged bool
	}{
		"unknown tool": {fmt.Errorf("%w: unknown tool %q", domain.ErrValidation, "x"), `{"error":"validation error: unknown tool \"x\""}`, false},
		"forbidden":    {fmt.Errorf("%w: secret", domain.ErrForbidden), `{"error":"forbidden: the user has no access to this tool or data"}`, false},
		"not found":    {fmt.Errorf("%w: secret", domain.ErrNotFound), `{"error":"not found"}`, false},
		"unavailable":  {fmt.Errorf("%w: secret", domain.ErrUnavailable), `{"error":"tool is temporarily unavailable"}`, true},
		"internal":     {errors.New("secret"), `{"error":"tool failed"}`, true},
		"own timeout":  {context.DeadlineExceeded, `{"error":"tool failed"}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			logs.Reset()
			failed := false
			tools := &assistantToolsFake{callFn: func(context.Context, string, string) (domain.ToolResult, error) {
				if !failed {
					failed = true
					// Данные рядом с ошибкой не должны попасть в ответ.
					return domain.ToolResult{Chats: []domain.ToolChat{{ID: 9}}, Degraded: true}, tc.err
				}
				return assistantChatResult(), nil
			}}
			session := &assistantSessionFake{steps: []assistantStep{
				func(context.Context) (domain.AssistantReply, error) {
					return domain.AssistantReply{ToolCalls: []domain.ToolCall{
						{ID: "a", Name: "bad", Arguments: "скидку"}, {ID: "b", Name: "search_chats"},
					}}, nil
				},
				assistantSays("Итог"),
			}}
			got, err := assistantAsk(t.Context(), tools, session, AssistantOptions{})
			if err != nil || got.Answer != "Итог" || got.Degraded || len(got.Chats) != 0 || !slices.Equal(got.ToolsUsed, []string{"search_chats"}) {
				t.Fatalf("answer = %+v, err = %v", got, err)
			}
			results := session.toolMessages()
			if len(results) != 2 || results[0].ToolCallID != "a" || results[0].Content != tc.want || results[1].ToolCallID != "b" {
				t.Fatalf("tool results = %+v", results)
			}
			if (logs.Len() > 0) != tc.logged || strings.Contains(logs.String(), "скидку") {
				t.Fatalf("logs = %q", logs.String())
			}
		})
	}
}

func TestAssistantQueryCards(t *testing.T) {
	many := make([]domain.ToolChat, 0, maxAssistantCards)
	for id := int64(1); id <= maxAssistantCards; id++ {
		many = append(many, domain.ToolChat{ID: id})
	}
	results := []domain.ToolResult{
		assistantChatResult(
			domain.ToolChat{ID: 2, ContactName: "Борис", Status: domain.ChatStatusNewLead, Reason: "Первая"},
			domain.ToolChat{ID: 1, ContactName: "Анна"}, domain.ToolChat{ID: 0, ContactName: "Без ID"}),
		assistantChatResult(
			domain.ToolChat{ID: 2, Status: domain.ChatStatusUnhappy, Reason: "Вторая"},
			domain.ToolChat{ID: 1, ContactName: "Анна К.", Reason: "Позже"}),
		assistantChatResult(many...),
	}
	tools := &assistantToolsFake{callFn: func(context.Context, string, string) (domain.ToolResult, error) {
		result := results[0]
		results = results[1:]
		return result, nil
	}}
	session := &assistantSessionFake{steps: []assistantStep{
		assistantSearches("a", "b"), assistantSearches("c"), assistantSays("Итог"),
	}}
	got, err := assistantAsk(t.Context(), tools, session, AssistantOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.AssistantChatCard{
		{ID: 2, ContactName: "Борис", Status: domain.ChatStatusUnhappy, Reason: "Первая", URL: "/chats?view=split&chat_id=2"},
		{ID: 1, ContactName: "Анна К.", Reason: "Позже", URL: "/chats?view=split&chat_id=1"},
	}
	if len(got.Chats) != maxAssistantCards || !reflect.DeepEqual(got.Chats[:2], want) || got.Chats[2].ID != 3 {
		t.Fatalf("cards = %+v", got.Chats)
	}
	if !slices.Equal(got.ToolsUsed, []string{"search_chats"}) {
		t.Fatalf("tools used = %v", got.ToolsUsed)
	}
}

func TestAssistantQueryRejectsUntrackedToolContent(t *testing.T) {
	full := make([]domain.ToolChat, maxAssistantCards)
	for i := range full {
		full[i].ID = int64(i + 1)
	}
	results := []domain.ToolResult{
		assistantChatResult(full...),
		{
			Chats:           []domain.ToolChat{{ID: 1, ContactName: "Rejected"}, {ID: maxAssistantCards + 1}},
			Content:         json.RawMessage(`{"text":"untracked"}`),
			SensitiveValues: []string{"untracked"},
			Degraded:        true,
		},
		assistantChatResult(domain.ToolChat{ID: 2, ContactName: "Updated"}),
	}
	tools := &assistantToolsFake{callFn: func(context.Context, string, string) (domain.ToolResult, error) {
		result := results[0]
		results = results[1:]
		return result, nil
	}}
	session := &assistantSessionFake{steps: []assistantStep{
		assistantSearches("a"), assistantSearches("b", "c"), assistantSays("Итог"),
	}}
	got, err := assistantAsk(t.Context(), tools, session, AssistantOptions{})
	if err != nil {
		t.Fatal(err)
	}
	messages := session.toolMessages()
	if len(messages) != 3 || !strings.Contains(messages[1].Content, "chat limit reached") ||
		strings.Contains(messages[1].Content, "untracked") || slices.Contains(session.sensitive, "untracked") {
		t.Fatalf("unexpected tool output: %+v, sensitive: %v", messages, session.sensitive)
	}
	if got.Degraded || len(got.Chats) != maxAssistantCards || got.Chats[0].ContactName != "" || got.Chats[1].ContactName != "Updated" {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestAssistantQueryStripsModelChatLinks(t *testing.T) {
	const links = "Ссылка на чат: [сайт](https://example.test/chat/60), [инструкция](/chat/help) и [раздел](#intro)"
	session := &assistantSessionFake{steps: []assistantStep{assistantSays(
		"Ссылка на чат: ![60](/chat/60). Ссылка на чат: [61](/chat/61). [Другой](/chats?view=split&chat_id=62). " +
			"Ссылка на чат: !chat-63. Ссылка на чат: !64. Ссылка на чат: [60](#). " + links,
	)}}
	got, err := assistantAsk(t.Context(), &assistantToolsFake{}, session, AssistantOptions{})
	if err != nil || got.Answer != "Чат 60. Чат 61. Другой. Чат 63. Чат 64. Чат 60. "+links || len(got.Chats) != 0 {
		t.Fatalf("answer = %+v, err = %v", got, err)
	}
}

func TestAssistantQueryCardsOnlyFromTools(t *testing.T) {
	session := &assistantSessionFake{steps: []assistantStep{assistantSays(`Чат /chats?view=split&chat_id=99 {"chat_id":98}`)}}
	got, err := newTestAssistant(&assistantToolsFake{}, session.factory, AssistantOptions{}).
		Query(t.Context(), assistantCompanyID, domain.AssistantQuery{
			Question: "Открой chat_id=97",
			History:  []domain.AssistantTurn{{Role: domain.AssistantRoleUser, Content: `{"chat_id":96}`}},
		})
	if err != nil || got.Chats == nil || len(got.Chats) != 0 || got.ToolsUsed == nil || len(got.ToolsUsed) != 0 {
		t.Fatalf("answer = %+v, err = %v", got, err)
	}
}

func TestAssistantQueryWithoutAvailableTools(t *testing.T) {
	session := &assistantSessionFake{steps: []assistantStep{assistantSays("Данных нет")}}
	got, err := assistantAsk(t.Context(), &assistantToolsFake{empty: true}, session, AssistantOptions{})
	if err != nil || got.Answer != "Данных нет" || len(session.requests) != 1 {
		t.Fatalf("answer = %+v, %d requests, err = %v", got, len(session.requests), err)
	}
	// Без собранных данных ошибка провайдера не заменяется запасным текстом.
	session = &assistantSessionFake{steps: []assistantStep{assistantFails(domain.ErrBadGateway)}}
	if _, err := assistantAsk(t.Context(), &assistantToolsFake{empty: true}, session, AssistantOptions{}); !errors.Is(err, domain.ErrBadGateway) {
		t.Fatalf("err = %v", err)
	}
}

func TestAssistantQueryHistory(t *testing.T) {
	user := func(text string) domain.AssistantTurn {
		return domain.AssistantTurn{Role: domain.AssistantRoleUser, Content: text}
	}
	reply := func(text string) domain.AssistantTurn {
		return domain.AssistantTurn{Role: domain.AssistantRoleAssistant, Content: text}
	}
	for name, tc := range map[string]struct {
		history []domain.AssistantTurn
		opts    AssistantOptions
		keep    int // сколько последних реплик остаётся
	}{
		"none":                    {nil, AssistantOptions{}, 0},
		"exact limits":            {[]domain.AssistantTurn{user("один"), reply("два")}, AssistantOptions{MaxHistoryMessages: 2, MaxHistoryChars: 7}, 2},
		"message limit":           {[]domain.AssistantTurn{user("1"), reply("2"), user("3"), reply("4")}, AssistantOptions{MaxHistoryMessages: 2}, 2},
		"char limit counts runes": {[]domain.AssistantTurn{user("длинная"), user("два"), reply("три")}, AssistantOptions{MaxHistoryChars: 12}, 2},
		"older short turn is not kept past a long one": {
			[]domain.AssistantTurn{user("а"), user("очень длинная"), user("б")}, AssistantOptions{MaxHistoryChars: 5}, 1},
		"newest turn is too long": {[]domain.AssistantTurn{user("а"), user("длинная")}, AssistantOptions{MaxHistoryChars: 3}, 0},
		"orphan reply is dropped": {[]domain.AssistantTurn{user("1"), reply("2"), user("3"), reply("4")}, AssistantOptions{MaxHistoryMessages: 3}, 2},
		"leading reply":           {[]domain.AssistantTurn{reply("Здравствуйте"), user("1")}, AssistantOptions{}, 1},
		"default message limit":   {slices.Repeat([]domain.AssistantTurn{user("1"), reply("2")}, 6), AssistantOptions{}, 10},
		"default char limit":      {[]domain.AssistantTurn{user("1"), user(strings.Repeat("я", DefaultAssistantMaxHistoryChars))}, AssistantOptions{}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			session := &assistantSessionFake{steps: []assistantStep{assistantSays("Итог")}}
			got, err := newTestAssistant(&assistantToolsFake{}, session.factory, tc.opts).
				Query(t.Context(), assistantCompanyID, domain.AssistantQuery{Question: "Вопрос", History: tc.history})
			if err != nil {
				t.Fatal(err)
			}
			messages := session.requests[0].messages
			sent := make([]domain.AssistantTurn, 0)
			for _, message := range messages[1 : len(messages)-1] {
				sent = append(sent, domain.AssistantTurn{Role: message.Role, Content: message.Content})
			}
			if want := tc.history[len(tc.history)-tc.keep:]; !slices.Equal(sent, want) {
				t.Fatalf("sent history = %+v, want %+v", sent, want)
			}
			if got.HistoryTruncated != (tc.keep < len(tc.history)) {
				t.Fatalf("history_truncated = %v", got.HistoryTruncated)
			}
		})
	}
}

func TestAssistantQueryValidation(t *testing.T) {
	turn := func(role domain.AssistantRole, text string) []domain.AssistantTurn {
		return []domain.AssistantTurn{{Role: role, Content: text}}
	}
	for name, tc := range map[string]struct {
		companyID int64
		query     domain.AssistantQuery
		ok        bool
	}{
		"company":           {0, domain.AssistantQuery{Question: "секрет"}, false},
		"blank question":    {7, domain.AssistantQuery{Question: " \n\t"}, false},
		"long question":     {7, domain.AssistantQuery{Question: strings.Repeat("я", 2001)}, false},
		"longest question":  {7, domain.AssistantQuery{Question: " " + strings.Repeat("я", 2000) + " "}, true},
		"invalid UTF-8":     {7, domain.AssistantQuery{Question: "секрет\xff"}, false},
		"system role":       {7, domain.AssistantQuery{Question: "а", History: turn(domain.AssistantRoleSystem, "секрет")}, false},
		"tool role":         {7, domain.AssistantQuery{Question: "а", History: turn(domain.AssistantRoleTool, "секрет")}, false},
		"unknown role":      {7, domain.AssistantQuery{Question: "а", History: turn("секрет", "секрет")}, false},
		"blank turn":        {7, domain.AssistantQuery{Question: "а", History: turn(domain.AssistantRoleUser, "  ")}, false},
		"invalid turn text": {7, domain.AssistantQuery{Question: "а", History: turn(domain.AssistantRoleUser, "секрет\xff")}, false},
		// Роль проверяется и у реплик, которые не вошли бы в лимит.
		"role outside the limit": {7, domain.AssistantQuery{Question: "а", History: append(
			turn(domain.AssistantRoleSystem, "секрет"), slices.Repeat(turn(domain.AssistantRoleUser, "а"), 20)...)}, false},
	} {
		t.Run(name, func(t *testing.T) {
			session := &assistantSessionFake{steps: []assistantStep{assistantSays("Итог")}}
			_, err := newTestAssistant(&assistantToolsFake{}, session.factory, AssistantOptions{}).Query(t.Context(), tc.companyID, tc.query)
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(err, domain.ErrValidation) || strings.Contains(err.Error(), "секрет") || len(session.requests) != 0 {
				t.Fatalf("err = %v, %d requests", err, len(session.requests))
			}
		})
	}
}

func TestAssistantQueryAccess(t *testing.T) {
	employeeID := int64(3)
	for name, tc := range map[string]struct {
		claims domain.AuthClaims
		ok     bool
	}{
		"manager":                       {domain.AuthClaims{CompanyID: 7, Role: domain.RoleManager, EmployeeID: &employeeID}, true},
		"manager of another company":    {domain.AuthClaims{CompanyID: 8, Role: domain.RoleManager, EmployeeID: &employeeID}, false},
		"owner of another company":      {domain.AuthClaims{CompanyID: 8, Role: domain.RoleOwner}, false},
		"manager without employee link": {domain.AuthClaims{CompanyID: 7, Role: domain.RoleManager}, false},
	} {
		t.Run(name, func(t *testing.T) {
			session := &assistantSessionFake{steps: []assistantStep{assistantSearches("a"), assistantSays("Итог")}}
			tools := &assistantToolsFake{callFn: func(ctx context.Context, _, _ string) (domain.ToolResult, error) {
				if claims, _ := domain.AuthClaimsFrom(ctx); !reflect.DeepEqual(claims, tc.claims) {
					t.Errorf("claims = %+v", claims)
				}
				return assistantChatResult(), nil
			}}
			_, err := assistantAsk(domain.WithAuthClaims(t.Context(), tc.claims), tools, session, AssistantOptions{})
			if tc.ok {
				if err != nil || len(tools.args) != 1 {
					t.Fatalf("err = %v, %d tool calls", err, len(tools.args))
				}
			} else if !errors.Is(err, domain.ErrForbidden) || len(session.requests) != 0 {
				t.Fatalf("err = %v, %d requests", err, len(session.requests))
			}
		})
	}
}

func TestAssistantQueryNotConfigured(t *testing.T) {
	sessions := func(session AssistantLLMSession) AssistantSessionFactory {
		return func() (AssistantLLMSession, error) { return session, nil }
	}
	tools := &assistantToolsFake{}
	for name, uc := range map[string]*AssistantUsecase{
		"nil tools":         newTestAssistant(nil, sessions(&assistantSessionFake{}), AssistantOptions{}),
		"typed nil tools":   newTestAssistant((*assistantToolsFake)(nil), sessions(&assistantSessionFake{}), AssistantOptions{}),
		"nil factory":       newTestAssistant(tools, nil, AssistantOptions{}),
		"nil session":       newTestAssistant(tools, sessions(nil), AssistantOptions{}),
		"typed nil session": newTestAssistant(tools, sessions((*assistantSessionFake)(nil)), AssistantOptions{}),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := uc.Query(t.Context(), 7, domain.AssistantQuery{Question: "а"}); !errors.Is(err, domain.ErrUnavailable) {
				t.Fatalf("err = %v", err)
			}
			if _, err := uc.Query(t.Context(), 7, domain.AssistantQuery{}); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("validation must come first, err = %v", err)
			}
		})
	}
}

func TestAssistantQueryLLMErrors(t *testing.T) {
	sentinels := []error{domain.ErrBadGateway, domain.ErrUnavailable, domain.ErrValidation, context.DeadlineExceeded, context.Canceled}
	for name, tc := range map[string]struct {
		err  error
		want error
	}{
		"4xx":              {fmt.Errorf("%w: status 400", domain.ErrBadGateway), domain.ErrBadGateway},
		"message assembly": {fmt.Errorf("%w: role", domain.ErrValidation), domain.ErrBadGateway},
		"input limit":      {fmt.Errorf("%w: limit", domain.ErrUnavailable), domain.ErrBadGateway},
		"request timeout":  {fmt.Errorf("%w: timed out: %w", domain.ErrUnavailable, context.DeadlineExceeded), context.DeadlineExceeded},
	} {
		check := func(t *testing.T, err error) {
			t.Helper()
			for _, sentinel := range sentinels {
				if got := errors.Is(err, sentinel); got != (sentinel == tc.want) {
					t.Errorf("errors.Is(%v, %v) = %v", err, sentinel, got)
				}
			}
			if err != nil && !strings.Contains(err.Error(), tc.err.Error()) {
				t.Errorf("cause is lost: %v", err)
			}
		}
		t.Run(name, func(t *testing.T) {
			session := &assistantSessionFake{steps: []assistantStep{assistantFails(tc.err)}}
			_, err := assistantAsk(t.Context(), &assistantToolsFake{}, session, AssistantOptions{})
			check(t, err)
			if len(session.requests) != 1 {
				t.Errorf("%d requests, want no retry", len(session.requests))
			}
			_, err = newTestAssistant(&assistantToolsFake{}, func() (AssistantLLMSession, error) { return nil, tc.err }, AssistantOptions{}).
				Query(t.Context(), 7, domain.AssistantQuery{Question: "а"})
			check(t, err)
		})
	}
}

func TestAssistantQueryRetry(t *testing.T) {
	for name, tc := range map[string]struct {
		steps    []assistantStep
		requests int
		elapsed  time.Duration
		failed   bool
	}{
		"Retry-After": {[]assistantStep{assistantFails(assistantRetryErr{3 * time.Second}), assistantSays("Итог")}, 2, 3 * time.Second, false},
		"default pause": {[]assistantStep{
			assistantFails(fmt.Errorf("%w: %w", domain.ErrUnavailable, ErrAIRetryable)), assistantSays("Итог")}, 2, summaryRetryBackoff, false},
		"only once": {[]assistantStep{assistantFails(assistantRetryErr{time.Second})}, 2, time.Second, true},
		"once per request": {[]assistantStep{
			assistantFails(assistantRetryErr{time.Second}), assistantSearches("a"),
			assistantFails(assistantRetryErr{time.Second}), assistantSays("Итог")}, 4, 2 * time.Second, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				session := &assistantSessionFake{steps: tc.steps}
				start := time.Now()
				got, err := assistantAsk(t.Context(), &assistantToolsFake{}, session, AssistantOptions{})
				if tc.failed {
					if !errors.Is(err, domain.ErrBadGateway) || errors.Is(err, domain.ErrUnavailable) || errors.Is(err, ErrAIRetryable) {
						t.Fatalf("err = %v", err)
					}
				} else if err != nil || got.Answer != "Итог" {
					t.Fatalf("answer = %+v, err = %v", got, err)
				}
				if elapsed := time.Since(start); len(session.requests) != tc.requests || elapsed != tc.elapsed {
					t.Fatalf("%d requests in %v, want %d in %v", len(session.requests), elapsed, tc.requests, tc.elapsed)
				}
			})
		})
	}
}

func TestAssistantQueryInterrupted(t *testing.T) {
	// Адаптер LLM сообщает о прерывании вместе с ErrUnavailable.
	hangingLLM := func(ctx context.Context) (domain.AssistantReply, error) {
		<-ctx.Done()
		return domain.AssistantReply{}, fmt.Errorf("%w: %w", domain.ErrUnavailable, ctx.Err())
	}
	hangingTool := func(err error) func(context.Context, string, string) (domain.ToolResult, error) {
		return func(ctx context.Context, _, _ string) (domain.ToolResult, error) {
			<-ctx.Done()
			return assistantChatResult(), err
		}
	}
	for name, tc := range map[string]struct {
		steps  []assistantStep
		callFn func(context.Context, string, string) (domain.ToolResult, error)
		calls  int
	}{
		"llm request":           {[]assistantStep{hangingLLM}, nil, 0},
		"final request":         {[]assistantStep{assistantSearches("a"), hangingLLM}, nil, 1},
		"retry pause":           {[]assistantStep{assistantFails(assistantRetryErr{9 * time.Second})}, nil, 0},
		"tool error":            {[]assistantStep{assistantSearches("a", "b")}, hangingTool(domain.ErrUnavailable), 1},
		"tool ignores deadline": {[]assistantStep{assistantSearches("a", "b")}, hangingTool(nil), 1},
	} {
		for _, want := range []error{context.DeadlineExceeded, context.Canceled} {
			t.Run(name+"/"+want.Error(), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					opts := AssistantOptions{Timeout: 5 * time.Second, MaxSteps: 1}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					if want == context.Canceled {
						opts.Timeout = 0 // 60 секунд по умолчанию
						time.AfterFunc(5*time.Second, cancel)
					}
					session := &assistantSessionFake{steps: tc.steps}
					tools := &assistantToolsFake{callFn: tc.callFn}
					start := time.Now()
					_, err := assistantAsk(ctx, tools, session, opts)
					if !errors.Is(err, want) || errors.Is(err, domain.ErrUnavailable) || errors.Is(err, domain.ErrBadGateway) {
						t.Fatalf("err = %v", err)
					}
					if elapsed := time.Since(start); elapsed != 5*time.Second {
						t.Fatalf("stopped after %v", elapsed)
					}
					if len(session.requests) != len(tc.steps) || len(tools.args) != tc.calls {
						t.Fatalf("%d requests, %d tool calls", len(session.requests), len(tools.args))
					}
				})
			})
		}
	}

	t.Run("default timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			_, err := assistantAsk(t.Context(), &assistantToolsFake{}, &assistantSessionFake{steps: []assistantStep{hangingLLM}}, AssistantOptions{})
			if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != DefaultAssistantTimeout {
				t.Fatalf("err = %v after %v", err, time.Since(start))
			}
		})
	})
}

func TestAssistantQueryConcurrent(t *testing.T) {
	tools := &assistantToolsFake{callFn: func(ctx context.Context, _, args string) (domain.ToolResult, error) {
		companyID, _ := domain.CompanyScopeFrom(ctx)
		if args != fmt.Sprint(companyID) {
			return domain.ToolResult{}, domain.ErrForbidden
		}
		return assistantChatResult(domain.ToolChat{ID: companyID}), nil
	}}
	// Вопрос каждого запроса становится аргументом его инструмента и ответом.
	uc := newTestAssistant(tools, func() (AssistantLLMSession, error) {
		s := &assistantSessionFake{}
		s.steps = []assistantStep{
			func(context.Context) (domain.AssistantReply, error) {
				question := s.requests[0].messages[1].Content
				return domain.AssistantReply{ToolCalls: []domain.ToolCall{{ID: "a", Name: "search_chats", Arguments: question}}}, nil
			},
			func(context.Context) (domain.AssistantReply, error) {
				return domain.AssistantReply{Content: s.requests[1].messages[1].Content}, nil
			},
		}
		return s, nil
	}, AssistantOptions{})

	var wg sync.WaitGroup
	for id := int64(1); id <= 30; id++ {
		wg.Go(func() {
			got, err := uc.Query(t.Context(), id, domain.AssistantQuery{Question: fmt.Sprint(id)})
			if err != nil || got.Answer != fmt.Sprint(id) || len(got.Chats) != 1 || got.Chats[0].ID != id {
				t.Errorf("query %d: %+v, err = %v", id, got, err)
			}
		})
	}
	wg.Wait()
}
