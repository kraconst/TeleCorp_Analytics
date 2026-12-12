package sim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

func TestLLMReplyCarriesRecentDialogue(t *testing.T) {
	const key = "test-key"
	requests := make(chan []llmMessage, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("unexpected method, path, or authentication")
		}
		var body struct {
			Model    string
			Messages []llmMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if body.Model != "sandbox-model" {
			t.Errorf("unexpected model %q", body.Model)
		}
		requests <- body.Messages
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":" новый ответ "}}]}`)
	}))
	defer server.Close()
	generator, err := NewLLMGenerator(server.URL+"/v1/", key, "sandbox-model", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var history []domain.Message
	for i := range 23 {
		direction := domain.MessageDirectionIn
		if i%2 == 1 {
			direction = domain.MessageDirectionOut
		}
		history = append(history, domain.Message{Direction: direction, Text: fmt.Sprintf("turn %d", i)})
	}
	reply, err := generator.Reply(t.Context(), "персона менеджера", history)
	if err != nil || reply != "новый ответ" {
		t.Fatalf("reply = %q, error = %v", reply, err)
	}
	messages := <-requests
	if len(messages) != 21 || messages[0] != (llmMessage{Role: "system", Content: "персона менеджера"}) {
		t.Fatalf("unexpected messages: %+v", messages)
	}
	for i, message := range messages[1:] {
		turn := i + 3
		role := "user"
		if turn%2 == 1 {
			role = "assistant"
		}
		if message.Role != role || message.Content != fmt.Sprintf("turn %d", turn) {
			t.Errorf("unexpected message at turn %d: %+v", turn, message)
		}
	}
}

func TestLLMReplyProviderErrorDoesNotExposeBody(t *testing.T) {
	const key = "private-test-key"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, r.Header.Get("Authorization"), http.StatusTooManyRequests)
	}))
	defer server.Close()
	generator, err := NewLLMGenerator(server.URL, key, "sandbox-model", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = generator.Reply(t.Context(), "persona", []domain.Message{{Direction: domain.MessageDirectionIn, Text: "hello"}})
	if err == nil || !strings.Contains(err.Error(), "429") || strings.Contains(err.Error(), key) {
		t.Fatalf("unexpected provider error: %v", err)
	}
}

func TestLLMReplyTimeout(t *testing.T) {
	unblock := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-unblock
	}))
	defer server.Close()
	defer close(unblock)
	generator, err := NewLLMGenerator(server.URL, "test-key", "sandbox-model", 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	_, err = generator.Reply(t.Context(), "persona", []domain.Message{{Direction: domain.MessageDirectionIn, Text: "hello"}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected request timeout, got %v", err)
	}
}

func TestLLMReplyRejectsRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/forwarded" {
			t.Error("redirect forwarded the dialogue")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, "/forwarded", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	generator, err := NewLLMGenerator(server.URL, "test-key", "sandbox-model", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = generator.Reply(t.Context(), "persona", []domain.Message{{Direction: domain.MessageDirectionIn, Text: "hello"}})
	if err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("expected redirect to be rejected, got %v", err)
	}
}
