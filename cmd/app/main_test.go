package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/config"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/search/opensearch"
	"github.com/kraconst/GO_server/internal/usecase"
	"github.com/kraconst/GO_server/internal/usecase/readtools"
)

type stubNoReplyChecker struct {
	calls atomic.Int32
	err   error
	tick  chan struct{}
}

func (s *stubNoReplyChecker) CheckNoReplyAlerts(ctx context.Context) (int, error) {
	s.calls.Add(1)
	if s.tick != nil {
		select {
		case s.tick <- struct{}{}:
		default:
		}
	}
	return 0, s.err
}

func TestRunNoReplyAlertWorker_PeriodicAndGracefulShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	checker := &stubNoReplyChecker{
		err:  errors.New("transient db error"),
		tick: make(chan struct{}, 8),
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		runNoReplyAlertWorker(ctx, checker, 10*time.Millisecond)
	}()

	// Wait for at least 2 ticks to confirm periodic execution even on error.
	for range 2 {
		select {
		case <-checker.tick:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for periodic no-reply check")
		}
	}

	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop after context cancellation")
	}

	if checker.calls.Load() < 2 {
		t.Fatalf("expected at least 2 checks, got %d", checker.calls.Load())
	}
}

// --- GET /health: проверка БД (RFC 06) ---

// stubPinger подменяет *sqlx.DB в проверке здоровья.
type stubPinger struct {
	err   error
	block bool // ждать отмены контекста, как подключение к неотвечающей базе
}

func (s stubPinger) PingContext(ctx context.Context) error {
	if s.block {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.err
}

func TestHealthChecker(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		if err := healthChecker(stubPinger{}, time.Second)(context.Background()); err != nil {
			t.Fatalf("expected nil, got %v", err)
		}
	})

	t.Run("returns ping error", func(t *testing.T) {
		want := errors.New("ping postgres: connection refused")
		if err := healthChecker(stubPinger{err: want}, time.Second)(context.Background()); !errors.Is(err, want) {
			t.Fatalf("expected the ping error, got %v", err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		start := time.Now()
		err := healthChecker(stubPinger{block: true}, 20*time.Millisecond)(context.Background())
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("ping was not limited by the timeout: %s", elapsed)
		}
	})

	t.Run("request cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- healthChecker(stubPinger{block: true}, time.Minute)(ctx) }()

		cancel()

		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled, got %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("ping ignored request cancellation")
		}
	})
}

// --- остановка фоновых воркеров (RFC 06) ---

func TestWaitWorkers(t *testing.T) {
	t.Run("finished", func(t *testing.T) {
		var workers sync.WaitGroup
		workers.Go(func() {})

		if err := waitWorkers(&workers, time.Second); err != nil {
			t.Fatalf("expected nil, got %v", err)
		}
	})

	t.Run("stuck", func(t *testing.T) {
		release := make(chan struct{})
		var workers sync.WaitGroup
		workers.Go(func() { <-release })
		start := time.Now()

		err := waitWorkers(&workers, 20*time.Millisecond)

		close(release)
		if !errors.Is(err, errWorkersStuck) {
			t.Fatalf("expected errWorkersStuck, got %v", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("wait was not limited by the timeout: %s", elapsed)
		}
	})
}

// Итог остановки: ошибка ожидания воркеров не теряется и делает результат ненулевым.
func TestFinishShutdown(t *testing.T) {
	stuckWorkers := func(t *testing.T) *sync.WaitGroup {
		release := make(chan struct{})
		var workers sync.WaitGroup
		workers.Go(func() { <-release })
		t.Cleanup(func() { close(release) })
		return &workers
	}

	t.Run("clean stop returns nil", func(t *testing.T) {
		captureSlog(t)
		var workers sync.WaitGroup
		workers.Go(func() {})

		if err := finishShutdown(func() {}, &workers, time.Second, nil, nil); err != nil {
			t.Fatalf("expected nil, got %v", err)
		}
	})

	t.Run("stuck workers make the result an error", func(t *testing.T) {
		err := finishShutdown(func() {}, stuckWorkers(t), 20*time.Millisecond, nil, nil)

		if !errors.Is(err, errWorkersStuck) {
			t.Fatalf("expected errWorkersStuck, got %v", err)
		}
	})

	t.Run("server and shutdown errors are kept", func(t *testing.T) {
		serveErr := errors.New("serve failed")
		shutdownErr := errors.New("shutdown failed")

		err := finishShutdown(func() {}, stuckWorkers(t), 20*time.Millisecond, serveErr, shutdownErr)

		for _, want := range []error{serveErr, shutdownErr, errWorkersStuck} {
			if !errors.Is(err, want) {
				t.Fatalf("result must contain %v, got %v", want, err)
			}
		}
	})

	t.Run("cancels the application context", func(t *testing.T) {
		captureSlog(t)
		canceled := false

		if err := finishShutdown(func() { canceled = true }, &sync.WaitGroup{}, time.Second, nil, nil); err != nil {
			t.Fatalf("expected nil, got %v", err)
		}

		if !canceled {
			t.Fatal("application context was not canceled")
		}
	})
}

// --- логирование и метрики синхронизации ---

// captureSlog подменяет логгер по умолчанию на JSON в буфер и восстанавливает его после теста.
func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(newJSONLogger(&logs))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

func decodeJSONLines(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line is not a JSON object: %v\n%s", err, line)
		}
		records = append(records, record)
	}
	return records
}

// После установки логгера main оставшиеся вызовы log.* выходят JSON-строками, а не текстом.
func TestStandardLogGoesThroughSlogDefault(t *testing.T) {
	logs := captureSlog(t)

	log.Println("legacy log line")

	records := decodeJSONLines(t, logs)
	if len(records) != 1 || records[0]["msg"] != "legacy log line" || records[0]["level"] != "INFO" {
		t.Fatalf("expected one INFO JSON record for log.Println, got %v", records)
	}
}

func TestReportTelegramSync(t *testing.T) {
	logs := captureSlog(t)
	metrics := handler.NewMetrics()

	reportTelegramSync(metrics, usecase.SyncAccountRef{CompanyID: 1, AccountID: 2},
		usecase.SyncResult{ChatsProcessed: 3, NewMessages: 5, NotificationsDropped: 1}, nil)
	reportTelegramSync(metrics, usecase.SyncAccountRef{CompanyID: 1, AccountID: 3},
		usecase.SyncResult{}, errors.New("flood wait"))
	// Нулевой аккаунт: список аккаунтов не получен.
	reportTelegramSync(metrics, usecase.SyncAccountRef{}, usecase.SyncResult{}, errors.New("list accounts"))

	out := string(metrics.Render(0))
	for _, line := range []string{
		`telecorp_telegram_sync_runs_total{result="ok"} 1`,
		`telecorp_telegram_sync_runs_total{result="error"} 2`,
	} {
		if !strings.Contains(out, line+"\n") {
			t.Fatalf("metrics are missing line %q:\n%s", line, out)
		}
	}
	if strings.Contains(out, `account_id="3"`) || strings.Contains(out, `account_id="0"`) {
		t.Fatalf("failed runs must not update the last success timestamp:\n%s", out)
	}

	var messages []string
	for _, record := range decodeJSONLines(t, logs) {
		messages = append(messages, fmt.Sprint(record["msg"]))
	}
	want := []string{"Telegram sync dropped chat notifications", "Telegram sync failed", "Telegram sync could not list accounts"}
	if !reflect.DeepEqual(messages, want) {
		t.Fatalf("log messages\n got: %v\nwant: %v", messages, want)
	}
}

// --- сборка поиска (RFC 09) ---

const (
	testSearchPassword = "os-secret-password-456"
	testEmbeddingKey   = "sk-embed-secret-789"
)

func enabledEmbedding() config.EmbeddingConfig {
	return config.EmbeddingConfig{
		BaseURL:    "https://embed.example.com/v1",
		APIKey:     testEmbeddingKey,
		Model:      "bge-m3",
		Dimensions: 1024,
	}
}

func assertNoSearchSecrets(t *testing.T, where, out string) {
	t.Helper()
	for _, secret := range []string{testSearchPassword, testEmbeddingKey} {
		if strings.Contains(out, secret) {
			t.Fatalf("%s leaks %q: %s", where, secret, out)
		}
	}
}

func TestNewSearchBackends_DisabledWithoutURL(t *testing.T) {
	logs := captureSlog(t)

	// Эмбеддинги настроены, но без OpenSearch эмбеддер не создаётся.
	index, embedder, err := newSearchBackends(config.SearchConfig{Index: config.DefaultOpenSearchIndex}, enabledEmbedding(), nil)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if index != nil || embedder != nil {
		t.Fatalf("expected literal nil index and embedder, got %#v, %#v", index, embedder)
	}
	if !strings.Contains(logs.String(), "search: OpenSearch disabled, PostgreSQL fallback") {
		t.Fatalf("expected PostgreSQL fallback log, got %s", logs.String())
	}
	assertNoSearchSecrets(t, "logs", logs.String())
}

func TestNewSearchBackends_FulltextOnly(t *testing.T) {
	logs := captureSlog(t)
	emb := enabledEmbedding()
	emb.Model = config.EmbeddingModelDisabled

	index, embedder, err := newSearchBackends(config.SearchConfig{
		URL:      "http://search.local:9200",
		Username: "admin",
		Password: testSearchPassword,
		Index:    config.DefaultOpenSearchIndex,
	}, emb, nil)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if embedder != nil {
		t.Fatalf("expected literal nil embedder, got %#v", embedder)
	}
	client, ok := index.(*opensearch.Client)
	if !ok || client == nil {
		t.Fatalf("expected *opensearch.Client, got %#v", index)
	}
	if client.IndexName() != "telecorp_messages-text" || client.VectorsEnabled() {
		t.Fatalf("expected text-only index, got %q (vectors=%t)", client.IndexName(), client.VectorsEnabled())
	}
	out := logs.String()
	for _, want := range []string{"search.local:9200", "telecorp_messages-text", "embeddings disabled"} {
		if !strings.Contains(out, want) {
			t.Fatalf("logs are missing %q: %s", want, out)
		}
	}
	assertNoSearchSecrets(t, "logs", out)
}

func TestNewSearchBackends_WithEmbeddings(t *testing.T) {
	logs := captureSlog(t)

	index, embedder, err := newSearchBackends(config.SearchConfig{
		URL:      "https://search.local:9200",
		Username: "admin",
		Password: testSearchPassword,
		Index:    "custom",
	}, enabledEmbedding(), nil)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if embedder == nil {
		t.Fatal("expected embedder to be created")
	}
	client, ok := index.(*opensearch.Client)
	if !ok || client == nil {
		t.Fatalf("expected *opensearch.Client, got %#v", index)
	}
	if client.IndexName() != "custom-bge-m3-1024" || !client.VectorsEnabled() {
		t.Fatalf("expected vector index custom-bge-m3-1024, got %q (vectors=%t)", client.IndexName(), client.VectorsEnabled())
	}
	out := logs.String()
	for _, want := range []string{"search.local:9200", "custom-bge-m3-1024", "embed.example.com", "bge-m3"} {
		if !strings.Contains(out, want) {
			t.Fatalf("logs are missing %q: %s", want, out)
		}
	}
	assertNoSearchSecrets(t, "logs", out)
}

func TestNewSearchBackends_InvalidConfig(t *testing.T) {
	validSearch := config.SearchConfig{URL: "http://search.local:9200", Index: config.DefaultOpenSearchIndex}
	cases := []struct {
		name   string
		search config.SearchConfig
		emb    config.EmbeddingConfig
	}{
		{"unsupported scheme", config.SearchConfig{URL: "ftp://search.local", Index: config.DefaultOpenSearchIndex}, config.EmbeddingConfig{}},
		{"password without username", config.SearchConfig{URL: "http://search.local:9200", Password: testSearchPassword, Index: config.DefaultOpenSearchIndex}, config.EmbeddingConfig{}},
		{"invalid index prefix", config.SearchConfig{URL: "http://search.local:9200", Index: "Bad Index"}, config.EmbeddingConfig{}},
		{"invalid embedding base URL", validSearch, config.EmbeddingConfig{BaseURL: "ftp://embed.example.com", APIKey: testEmbeddingKey, Model: "bge-m3", Dimensions: 1024}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			captureSlog(t)
			index, embedder, err := newSearchBackends(tc.search, tc.emb, nil)
			if err == nil {
				t.Fatal("expected configuration error, got nil")
			}
			if index != nil || embedder != nil {
				t.Fatalf("expected nil backends on error, got %#v, %#v", index, embedder)
			}
			assertNoSearchSecrets(t, "error", err.Error())
		})
	}
}

// stubIndexEnsurer подменяет *usecase.SearchUsecase при создании индекса на старте.
type stubIndexEnsurer struct {
	err   error
	block bool // ждать отмены контекста, как неотвечающий OpenSearch
	calls atomic.Int32
}

func (s *stubIndexEnsurer) EnsureIndex(ctx context.Context) error {
	s.calls.Add(1)
	if s.block {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.err
}

func TestEnsureSearchIndex(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		logs := captureSlog(t)
		stub := &stubIndexEnsurer{}

		ensureSearchIndex(context.Background(), stub, time.Second)

		if stub.calls.Load() != 1 || !strings.Contains(logs.String(), "search: OpenSearch index ready") {
			t.Fatalf("expected one call and ready log, got %d calls: %s", stub.calls.Load(), logs.String())
		}
	})

	t.Run("error is logged as warning and does not stop startup", func(t *testing.T) {
		logs := captureSlog(t)

		ensureSearchIndex(context.Background(), &stubIndexEnsurer{err: errors.New("opensearch unavailable")}, time.Second)

		records := decodeJSONLines(t, logs)
		if len(records) != 1 || records[0]["level"] != "WARN" || !strings.Contains(fmt.Sprint(records[0]["error"]), "opensearch unavailable") {
			t.Fatalf("expected one WARN record with the error, got %v", records)
		}
	})

	t.Run("bounded by timeout", func(t *testing.T) {
		captureSlog(t)
		start := time.Now()

		ensureSearchIndex(context.Background(), &stubIndexEnsurer{block: true}, 20*time.Millisecond)

		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("index setup was not limited by the timeout: %s", elapsed)
		}
	})
}

func TestHTTPRequestBudget(t *testing.T) {
	cases := []struct {
		name                       string
		aiTimeout, assistant, want time.Duration
	}{
		{"assistant is longer", 30 * time.Second, time.Minute, 65 * time.Second},
		{"AI request is longer", 2 * time.Minute, time.Minute, 125 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := httpRequestBudget(tc.aiTimeout, tc.assistant); got != tc.want {
				t.Fatalf("httpRequestBudget() = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestMCPToolTimeout(t *testing.T) {
	for budget, want := range map[time.Duration]time.Duration{
		httpRequestBudget(30*time.Second, time.Minute):    30 * time.Second,
		httpRequestBudget(10*time.Second, 20*time.Second): 20 * time.Second,
	} {
		if got := mcpToolTimeout(budget); got != want || got >= budget {
			t.Errorf("mcpToolTimeout(%s) = %s, want %s", budget, got, want)
		}
	}
}

const testAPIToken = "tca_main-test-secret"

type stubTokenAuth struct{}

func (stubTokenAuth) Authenticate(_ context.Context, secret string) (domain.AuthClaims, int64, error) {
	if secret != testAPIToken {
		return domain.AuthClaims{}, 0, domain.ErrInvalidCredentials
	}
	return domain.AuthClaims{UserID: 5, CompanyID: 1, Role: domain.RoleOwner}, 7, nil
}

// MCP собирается без AI-конфигурации; MCP_ENABLED, MCP_ALLOWED_ORIGINS и предел размера результата действуют.
func TestMountMCP(t *testing.T) {
	const toolsList = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	const searchChats = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_chats","arguments":{}}}`
	enabled := config.MCPConfig{Enabled: true, AllowedOrigins: []string{"https://mcp.example.com"}}
	cases := []struct {
		name, token, origin, body string
		cfg                       config.MCPConfig
		wantStatus                int
		wantBody                  string
	}{
		{"lists tools", testAPIToken, "", toolsList, enabled, http.StatusOK, `"name":"search_chats"`},
		{"limits the result", testAPIToken, "", searchChats, enabled, http.StatusOK, `\"truncated\":true`},
		{"allowed origin", testAPIToken, "https://mcp.example.com", toolsList, enabled, http.StatusOK, `"name":"search_chats"`},
		{"other origin", testAPIToken, "https://evil.example.com", toolsList, enabled, http.StatusForbidden, "origin"},
		{"unknown token", "tca_other", "", toolsList, enabled, http.StatusUnauthorized, "unauthorized"},
		{"disabled", testAPIToken, "", toolsList, config.MCPConfig{}, http.StatusNotFound, "MCP is disabled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureSlog(t)
			h := handler.New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			mountMCP(h, tc.cfg, readtools.Dependencies{Chats: stubChats{}, MaxContentChars: 2000}, stubTokenAuth{}, time.Minute)

			req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+tc.token)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			h.InitRoutes().ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus || !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Fatalf("status = %d, body = %.500s; want %d with %q", rec.Code, rec.Body, tc.wantStatus, tc.wantBody)
			}
			if strings.Contains(logs.String(), tc.token) {
				t.Fatal("log contains the API token")
			}
		})
	}
}

const testAssistantKey = "sk-assistant-secret-123"

type stubContactNames struct{ calls atomic.Int64 }

func (s *stubContactNames) FindNamesInText(context.Context, int64, string) ([]string, error) {
	s.calls.Add(1)
	return nil, nil
}

func assistantTestConfig(baseURL string) (config.AIConfig, config.AssistantConfig) {
	return config.AIConfig{BaseURL: baseURL, APIKey: testAssistantKey, Timeout: 5 * time.Second, MaxChars: 12000},
		config.AssistantConfig{Model: "gpt-tools", Timeout: 10 * time.Second, MaxSteps: 2, MaxHistoryMessages: 10, MaxHistoryChars: 8000}
}

func TestRecognizerConfig(t *testing.T) {
	if r, err := newRecognizer(config.NERConfig{Enabled: false}); err != nil || r != nil {
		t.Fatalf("unexpected recognizer when disabled: %T, %v", r, err)
	}
	if _, err := newRecognizer(config.NERConfig{Enabled: true, URL: "http://external.example:8091", Timeout: time.Second}); err == nil {
		t.Fatal("accepted remote NER endpoint")
	}
}

func TestRecognizerFailureBlocksAllAIClients(t *testing.T) {
	var nerCalls, modelCalls atomic.Int32
	ner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nerCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer ner.Close()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		modelCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer model.Close()
	r, err := newRecognizer(config.NERConfig{Enabled: true, URL: ner.URL, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	aiCfg, assistantCfg := assistantTestConfig(model.URL)
	aiCfg.Model = "summary"
	summary, err := newSummarizer(aiCfg, r)
	if err != nil {
		t.Fatal(err)
	}
	assistant, err := newAssistant(aiCfg, assistantCfg, readtools.Dependencies{Chats: stubChats{}}, &stubContactNames{}, r)
	if err != nil {
		t.Fatal(err)
	}
	emb := enabledEmbedding()
	emb.BaseURL = model.URL
	_, embedder, err := newSearchBackends(config.SearchConfig{URL: model.URL, Index: config.DefaultOpenSearchIndex}, emb, r)
	if err != nil {
		t.Fatal(err)
	}
	if nerCalls.Load() != 0 {
		t.Fatal("NER called during startup")
	}
	const text = "Что заказала Анна?"
	ctx := context.Background()
	_, err = summary.AnalyzeChat(ctx, usecase.AnalyzeChatInput{Messages: []domain.Message{{Text: text, Direction: "in"}}})
	if !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("summary: expected unavailable, got %v", err)
	}
	_, err = assistant.Query(ctx, 1, domain.AssistantQuery{Question: text})
	// Query maps session failures to ErrBadGateway.
	if !errors.Is(err, domain.ErrBadGateway) {
		t.Errorf("assistant: expected gateway error, got %v", err)
	}
	_, err = embedder.Embed(ctx, []string{text})
	if !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("embedding: expected unavailable, got %v", err)
	}
	if nerCalls.Load() != 3 || modelCalls.Load() != 0 {
		t.Errorf("NER calls=%d, model calls=%d, want 3 and 0", nerCalls.Load(), modelCalls.Load())
	}
}

func TestNewAssistant_Disabled(t *testing.T) {
	aiCfg, cfg := assistantTestConfig("")
	noKey := aiCfg
	noKey.APIKey = " "
	noModel := cfg
	noModel.Model = " "
	cases := []struct {
		name string
		ai   config.AIConfig
		cfg  config.AssistantConfig
	}{
		{"no key", noKey, cfg},
		{"no model", aiCfg, noModel},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := newAssistant(tc.ai, tc.cfg, readtools.Dependencies{}, &stubContactNames{}, nil)
			if err != nil || got != nil {
				t.Fatalf("newAssistant() = %v, %v, want nil, nil", got, err)
			}
		})
	}
}

func TestNewAssistant_InvalidBaseURL(t *testing.T) {
	aiCfg, cfg := assistantTestConfig("ftp://llm.example.com")
	got, err := newAssistant(aiCfg, cfg, readtools.Dependencies{}, &stubContactNames{}, nil)
	if err == nil || got != nil {
		t.Fatalf("newAssistant() = %v, %v, want an error", got, err)
	}
	if strings.Contains(err.Error(), testAssistantKey) {
		t.Fatal("error contains the API key")
	}
}

// stubChats возвращает чаты с длинными тегами, чтобы результат инструмента превысил предел.
type stubChats struct{}

func (stubChats) ListByFilter(_ context.Context, filter domain.ChatFilter) ([]domain.Chat, error) {
	chats := make([]domain.Chat, 0, filter.Limit)
	for id := int64(1); id <= int64(filter.Limit); id++ {
		chats = append(chats, domain.Chat{ID: id})
	}
	return chats, nil
}

func (stubChats) GetDetails(_ context.Context, _, id int64) (*usecase.ChatDetails, error) {
	return &usecase.ChatDetails{
		Chat:    domain.Chat{ID: id, Tags: []domain.Tag{{Slug: strings.Repeat("a", 500)}}},
		Contact: &domain.Contact{ID: id, Name: "Клиент"},
	}, nil
}

// Собранный ассистент обращается к LLM с моделью ассистента и инструментами каталога, а
// AI_MAX_CHARS, ASSISTANT_MAX_STEPS и ASSISTANT_MAX_HISTORY_MESSAGES действуют.
func TestNewAssistant_AppliesConfig(t *testing.T) {
	type llmRequest struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		Tools []json.RawMessage `json:"tools"`
	}
	var mu sync.Mutex
	var requests []llmRequest
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body llmRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests = append(requests, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		// Пока инструменты доступны, модель просит ещё один вызов: цикл останавливает только MaxSteps.
		if len(body.Tools) > 0 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"search_chats","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"Готово"},"finish_reason":"stop"}]}`)
	}))
	defer llm.Close()

	logs := captureSlog(t)
	names := &stubContactNames{}
	aiCfg, cfg := assistantTestConfig(llm.URL)
	aiCfg.MaxChars = 2000
	cfg.MaxSteps = 1
	cfg.MaxHistoryMessages = 1
	assistant, err := newAssistant(aiCfg, cfg, readtools.Dependencies{Chats: stubChats{}}, names, nil)
	if err != nil || assistant == nil {
		t.Fatalf("newAssistant() = %v, %v", assistant, err)
	}
	answer, err := assistant.Query(context.Background(), 1, domain.AssistantQuery{
		Question: "Кто ждёт ответа?",
		History: []domain.AssistantTurn{
			{Role: domain.AssistantRoleUser, Content: "первый"},
			{Role: domain.AssistantRoleAssistant, Content: "второй"},
		},
	})
	if err != nil {
		t.Fatalf("Query() error = %v", err)
	}
	if answer.Answer != "Готово" || !answer.HistoryTruncated || names.calls.Load() == 0 {
		t.Fatalf("answer = %q, history truncated = %t, name lookups = %d", answer.Answer, answer.HistoryTruncated, names.calls.Load())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 || len(requests[0].Tools) == 0 || len(requests[1].Tools) != 0 {
		t.Fatalf("got %d LLM requests, want one with tools and one without", len(requests))
	}
	var toolResult string
	for i, request := range requests {
		if request.Model != "gpt-tools" {
			t.Errorf("request %d model = %q", i, request.Model)
		}
		for _, message := range request.Messages {
			if message.Role == "tool" {
				toolResult = message.Content
			}
		}
	}
	if !strings.Contains(toolResult, `"truncated":true`) {
		t.Errorf("tool result is not limited by AI_MAX_CHARS: %.200q", toolResult)
	}
	if strings.Contains(logs.String(), testAssistantKey) {
		t.Fatal("log contains the API key")
	}
}
