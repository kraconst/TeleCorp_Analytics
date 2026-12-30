package usecase_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/ai"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
	"github.com/kraconst/GO_server/internal/usecase/readtools"
)

var (
	_ usecase.AssistantLLMSession = (*ai.AssistantSession)(nil)
	_ usecase.AssistantTools      = (*readtools.Catalog)(nil)
)

// integrationChats отдаёт один чат с контактом и запоминает поисковый запрос.
type integrationChats struct{ query string }

func (c *integrationChats) ListByFilter(_ context.Context, f domain.ChatFilter) ([]domain.Chat, error) {
	c.query = f.Query
	return []domain.Chat{{ID: 5}}, nil
}

func (c *integrationChats) GetDetails(context.Context, int64, int64) (*usecase.ChatDetails, error) {
	return &usecase.ChatDetails{
		Chat:    domain.Chat{ID: 5, Status: domain.ChatStatusNegotiation},
		Contact: &domain.Contact{Name: "Иван Петров", Username: "ivan_petrov"},
	}, nil
}

type integrationMessages struct{ text string }

func (m integrationMessages) ListRecentByChat(context.Context, int64, int64, int) ([]domain.Message, error) {
	return []domain.Message{{ID: 1, ChatID: 5, Direction: domain.MessageDirectionIn, Text: m.text}}, nil
}

type integrationNames []string

func (n integrationNames) FindNamesInText(_ context.Context, _ int64, text string) ([]string, error) {
	return slices.DeleteFunc(slices.Clone(n), func(name string) bool { return !strings.Contains(text, name) }), nil
}

// Настоящие каталог и AI-клиент: провайдер ни в одном запросе не видит имён из истории и вопроса и
// обрезанного телефона из результата инструмента, а пользователь получает восстановленный ответ.
func TestAssistantHidesNamesFromProvider(t *testing.T) {
	token := regexp.MustCompile(`\[(?:PERSON|VALUE)_[A-Z]{12}_[1-9][0-9]*\]`)
	toolCall := func(id, name string, args map[string]any) map[string]any {
		encoded, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(encoded)}}
	}

	var bodies []string
	var surname string // метка слова «Петров» из вопроса
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		bodies = append(bodies, string(body))
		var request struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &request); err != nil || len(request.Messages) < 4 {
			t.Errorf("unexpected request %s: %v", body, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		message := map[string]any{"content": surname + " ждёт ответа."}
		if len(bodies) == 1 {
			surname = token.FindString(request.Messages[3].Content)
			message = map[string]any{"content": nil, "tool_calls": []any{
				toolCall("a", readtools.ToolSearchChats, map[string]any{"query": surname}),
				toolCall("b", readtools.ToolGetChatDetails, map[string]any{"chat_id": 5}),
			}}
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": message}}}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()

	client, err := ai.NewClient(server.URL, "test-key", "test-model", 10*time.Second, 1000)
	if err != nil {
		t.Fatal(err)
	}
	chats := &integrationChats{}
	// После 999 символов от номера остаётся «+7 999 123-4»: такую часть адаптер LLM не скрывает.
	messages := integrationMessages{text: strings.Repeat("слово ", 164) + "ну +7 999 123-45-67 звоните"}
	uc := usecase.NewAssistantUsecase(
		readtools.NewCatalog(readtools.Dependencies{Chats: chats, Messages: messages}),
		func() (usecase.AssistantLLMSession, error) { return client.NewAssistantSession() },
		usecase.AssistantOptions{},
	)
	uc.SetContactNames(integrationNames{"Иван", "Петров", "Иван Петров", "Сидорова"})

	got, err := uc.Query(t.Context(), 7, domain.AssistantQuery{
		Question: "Что ещё писал Петров?",
		History: []domain.AssistantTurn{
			{Role: domain.AssistantRoleUser, Content: "Кто ждёт ответа?"},
			{Role: domain.AssistantRoleAssistant, Content: "Ждут Иван Петров и Сидорова."},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Answer != "Петров ждёт ответа." || len(got.Chats) != 1 || got.Chats[0].ContactName != "Иван Петров" {
		t.Fatalf("answer = %+v", got)
	}
	if chats.query != "Петров" {
		t.Fatalf("the tool got query %q", chats.query)
	}
	if len(bodies) != 2 || surname == "" {
		t.Fatalf("%d requests, token %q", len(bodies), surname)
	}
	for i, body := range bodies {
		for _, hidden := range []string{"Иван", "Петров", "Сидорова", "ivan_petrov", "999", "123-"} {
			if strings.Contains(body, hidden) {
				t.Errorf("request %d exposes %q: %s", i+1, hidden, body)
			}
		}
		// Метка одного значения не меняется между шагами.
		if !strings.Contains(body, "Что ещё писал "+surname+"?") {
			t.Errorf("request %d has another token in the question: %s", i+1, body)
		}
	}
}
