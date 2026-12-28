package config

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

const testAPIKey = "sk-test-secret-value-123"

var aiEnvKeys = []string{
	"NER_ENABLED",
	"NER_URL",
	"NER_TIMEOUT",
	"AI_API_BASE_URL",
	"AI_API_KEY",
	"AI_MODEL",
	"AI_TIMEOUT",
	"AI_MAX_MESSAGES",
	"AI_MAX_CHARS",
}

// assistantEnvKeys — переменные ассистента (RFC 10); ASSISTANT_MODEL наследует AI_MODEL.
var assistantEnvKeys = []string{
	"ASSISTANT_MODEL",
	"ASSISTANT_TIMEOUT",
	"ASSISTANT_MAX_STEPS",
	"ASSISTANT_MAX_HISTORY_MESSAGES",
	"ASSISTANT_MAX_HISTORY_CHARS",
}

// mcpEnvKeys — переменные MCP и API-токенов (RFC 10, этап B).
var mcpEnvKeys = []string{
	"MCP_ENABLED",
	"MCP_ALLOWED_ORIGINS",
	"API_TOKEN_MAX_TTL",
}

// searchEnvKeys — переменные поиска (RFC 09); EMBEDDING_* наследуют AI_*.
var searchEnvKeys = []string{
	"OPENSEARCH_URL",
	"OPENSEARCH_USERNAME",
	"OPENSEARCH_PASSWORD",
	"OPENSEARCH_INDEX",
	"EMBEDDING_API_BASE_URL",
	"EMBEDDING_API_KEY",
	"EMBEDDING_MODEL",
	"EMBEDDING_DIMENSIONS",
}

// clearAIEnv сбрасывает AI-переменные и наследующие их переменные поиска на время
// теста (пустое значение = не задано), чтобы окружение не влияло на Load.
func clearAIEnv(t *testing.T) {
	t.Helper()
	for _, k := range aiEnvKeys {
		t.Setenv(k, "")
	}
	for _, k := range searchEnvKeys {
		t.Setenv(k, "")
	}
	for _, k := range assistantEnvKeys {
		t.Setenv(k, "")
	}
	for _, k := range mcpEnvKeys {
		t.Setenv(k, "")
	}
}

func TestLoadNER(t *testing.T) {
	clearAIEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.NER.Enabled || cfg.NER.URL != "http://127.0.0.1:8091" || cfg.NER.Timeout != 15*time.Second {
		t.Fatal("unexpected NER defaults")
	}
	t.Setenv("NER_ENABLED", "false")
	t.Setenv("NER_URL", "http://slovnet:8091")
	t.Setenv("NER_TIMEOUT", "2s")
	cfg, err = Load()
	if err != nil || cfg.NER.Enabled || cfg.NER.URL != "http://slovnet:8091" || cfg.NER.Timeout != 2*time.Second {
		t.Fatalf("unexpected NER overrides, error: %v", err)
	}
	for _, tc := range []struct{ key, value string }{
		{"NER_ENABLED", "flase"}, {"NER_TIMEOUT", "0s"}, {"NER_TIMEOUT", "301s"},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("expected error for %s, got %v", tc.key, err)
			}
		})
	}
}

func TestLoad_MCP(t *testing.T) {
	const day = 24 * time.Hour
	cases := []struct {
		name string
		env  map[string]string
		want MCPConfig
	}{
		{"defaults", nil, MCPConfig{Enabled: true, TokenMaxTTL: 90 * day}},
		{"blank values are defaults", map[string]string{"MCP_ENABLED": " ", "MCP_ALLOWED_ORIGINS": "  ", "API_TOKEN_MAX_TTL": " "},
			MCPConfig{Enabled: true, TokenMaxTTL: 90 * day}},
		{"explicit values", map[string]string{
			"MCP_ENABLED":         " false ",
			"MCP_ALLOWED_ORIGINS": " https://a.example.com , http://localhost:6274 ",
			"API_TOKEN_MAX_TTL":   " 24h ",
		}, MCPConfig{AllowedOrigins: []string{"https://a.example.com", "http://localhost:6274"}, TokenMaxTTL: day}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearAIEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if !reflect.DeepEqual(cfg.MCP, tc.want) {
				t.Fatalf("MCP = %+v, want %+v", cfg.MCP, tc.want)
			}
		})
	}
}

func TestLoad_MCPInvalidValues(t *testing.T) {
	cases := map[string][]string{
		"MCP_ENABLED":         {"abc-value", "yes", "2"},
		"MCP_ALLOWED_ORIGINS": {"abc-value", "*", "https://a.example.com/", "ftp://a.example.com", "https://a.example.com,"},
		"API_TOKEN_MAX_TTL":   {"abc-value", "90", "90d", "0s", "-24h", "23h59m"},
	}
	for key, values := range cases {
		for _, value := range values {
			t.Run(key+"="+value, func(t *testing.T) {
				clearAIEnv(t)
				t.Setenv(key, value)
				_, err := Load()
				if err == nil {
					t.Fatal("Load() error = nil")
				}
				if !strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "abc-value") {
					t.Fatalf("error must name the variable and not its value: %v", err)
				}
			})
		}
	}

	t.Run("all errors are reported", func(t *testing.T) {
		clearAIEnv(t)
		for key := range cases {
			t.Setenv(key, "bad")
		}
		_, err := Load()
		if err == nil {
			t.Fatal("Load() error = nil")
		}
		for key := range cases {
			if !strings.Contains(err.Error(), key) {
				t.Errorf("error does not name %s: %v", key, err)
			}
		}
	})
}

func TestLoad_Assistant(t *testing.T) {
	defaults := AssistantConfig{Timeout: 60 * time.Second, MaxSteps: 5, MaxHistoryMessages: 10, MaxHistoryChars: 8000}
	inherited := defaults
	inherited.Model = "gpt-test"
	cases := []struct {
		name string
		env  map[string]string
		want AssistantConfig
	}{
		{"defaults", nil, defaults},
		{"model inherits AI_MODEL", map[string]string{"AI_MODEL": " gpt-test ", "ASSISTANT_MODEL": "  "}, inherited},
		{"explicit values", map[string]string{
			"AI_MODEL":                       "gpt-test",
			"ASSISTANT_MODEL":                " gpt-tools ",
			"ASSISTANT_TIMEOUT":              "5m",
			"ASSISTANT_MAX_STEPS":            "10",
			"ASSISTANT_MAX_HISTORY_MESSAGES": "1",
			"ASSISTANT_MAX_HISTORY_CHARS":    " 500 ",
		}, AssistantConfig{Model: "gpt-tools", Timeout: 5 * time.Minute, MaxSteps: 10, MaxHistoryMessages: 1, MaxHistoryChars: 500}},
		{"lower step bound", map[string]string{"ASSISTANT_MAX_STEPS": "1"},
			AssistantConfig{Timeout: 60 * time.Second, MaxSteps: 1, MaxHistoryMessages: 10, MaxHistoryChars: 8000}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearAIEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.Assistant != tc.want {
				t.Fatalf("Assistant = %+v, want %+v", cfg.Assistant, tc.want)
			}
		})
	}
}

func TestLoad_AssistantInvalidValues(t *testing.T) {
	cases := map[string][]string{
		"ASSISTANT_TIMEOUT":              {"abc-value", "60", "0s", "-5s", "5m1s"},
		"ASSISTANT_MAX_STEPS":            {"abc-value", "0", "11", "-1", "1.5"},
		"ASSISTANT_MAX_HISTORY_MESSAGES": {"abc-value", "0", "-1"},
		"ASSISTANT_MAX_HISTORY_CHARS":    {"abc-value", "0", "-1"},
	}
	for key, values := range cases {
		for _, value := range values {
			t.Run(key+"="+value, func(t *testing.T) {
				clearAIEnv(t)
				t.Setenv(key, value)
				_, err := Load()
				if err == nil {
					t.Fatal("Load() error = nil")
				}
				if !strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "abc-value") {
					t.Fatalf("error must name the variable and not its value: %v", err)
				}
			})
		}
	}

	t.Run("all errors are reported", func(t *testing.T) {
		clearAIEnv(t)
		for key := range cases {
			t.Setenv(key, "bad")
		}
		_, err := Load()
		if err == nil {
			t.Fatal("Load() error = nil")
		}
		for key := range cases {
			if !strings.Contains(err.Error(), key) {
				t.Errorf("error does not name %s: %v", key, err)
			}
		}
	})
}

func TestLoad_AIDefaults(t *testing.T) {
	clearAIEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := AIConfig{
		BaseURL:     "https://api.openai.com/v1",
		APIKey:      "",
		Model:       "",
		Timeout:     30 * time.Second,
		MaxMessages: 50,
		MaxChars:    12000,
	}
	if cfg.AI != want {
		t.Fatalf("AI defaults = %v, want %v", cfg.AI, want)
	}
	if cfg.AI.Enabled() {
		t.Fatal("Enabled() = true without AI_API_KEY")
	}
}

func TestLoad_AIValidValues(t *testing.T) {
	clearAIEnv(t)
	t.Setenv("AI_API_BASE_URL", " https://llm.example.com/v1 ")
	t.Setenv("AI_API_KEY", " "+testAPIKey+" ")
	t.Setenv("AI_MODEL", " gpt-test ")
	t.Setenv("AI_TIMEOUT", "1m30s")
	t.Setenv("AI_MAX_MESSAGES", "20")
	t.Setenv("AI_MAX_CHARS", " 5000 ")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := AIConfig{
		BaseURL:     "https://llm.example.com/v1",
		APIKey:      testAPIKey,
		Model:       "gpt-test",
		Timeout:     90 * time.Second,
		MaxMessages: 20,
		MaxChars:    5000,
	}
	if cfg.AI != want {
		t.Fatalf("AI = %v, want %v", cfg.AI, want)
	}
	if !cfg.AI.Enabled() {
		t.Fatal("Enabled() = false with AI_API_KEY set")
	}
}

func TestLoad_AIInvalidValues(t *testing.T) {
	cases := []struct {
		key   string
		value string
	}{
		{"AI_TIMEOUT", "abc"},
		{"AI_TIMEOUT", "30"},
		{"AI_TIMEOUT", "0s"},
		{"AI_TIMEOUT", "-5s"},
		{"AI_TIMEOUT", "5m1s"},
		{"AI_TIMEOUT", "1000h"},
		{"AI_MAX_MESSAGES", "abc"},
		{"AI_MAX_MESSAGES", "0"},
		{"AI_MAX_MESSAGES", "-1"},
		{"AI_MAX_MESSAGES", "1.5"},
		{"AI_MAX_CHARS", "abc"},
		{"AI_MAX_CHARS", "0"},
		{"AI_MAX_CHARS", "-100"},
	}
	for _, tc := range cases {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			clearAIEnv(t)
			t.Setenv("AI_API_KEY", testAPIKey)
			t.Setenv(tc.key, tc.value)

			_, err := Load()
			if err == nil {
				t.Fatalf("Load() error = nil, want error for %s", tc.key)
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.key) {
				t.Errorf("error %q does not mention %s", msg, tc.key)
			}
			if strings.Contains(msg, testAPIKey) {
				t.Errorf("error leaks API key: %q", msg)
			}
		})
	}
}

func TestLoad_AITimeoutUpperBoundInclusive(t *testing.T) {
	clearAIEnv(t)
	t.Setenv("AI_TIMEOUT", "5m")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v, want nil for AI_TIMEOUT=5m", err)
	}
	if cfg.AI.Timeout != MaxAITimeout {
		t.Fatalf("Timeout = %s, want %s", cfg.AI.Timeout, MaxAITimeout)
	}
}

func TestLoad_AITimeoutTooLargeMessage(t *testing.T) {
	clearAIEnv(t)
	t.Setenv("AI_TIMEOUT", "1000h")

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "AI_TIMEOUT must be at most 5m") {
		t.Fatalf("Load() error = %v, want upper-bound error", err)
	}
	if strings.Contains(err.Error(), "1000h") {
		t.Errorf("error leaks value: %q", err.Error())
	}
}

func TestLoad_AIMultipleInvalidValues(t *testing.T) {
	clearAIEnv(t)
	t.Setenv("AI_TIMEOUT", "bad")
	t.Setenv("AI_MAX_MESSAGES", "0")
	t.Setenv("AI_MAX_CHARS", "-1")

	_, err := Load()
	if err == nil {
		t.Fatal("Load() error = nil, want error")
	}
	for _, k := range []string{"AI_TIMEOUT", "AI_MAX_MESSAGES", "AI_MAX_CHARS"} {
		if !strings.Contains(err.Error(), k) {
			t.Errorf("error %q does not mention %s", err.Error(), k)
		}
	}
}

func TestAIConfig_Enabled(t *testing.T) {
	cases := []struct {
		key  string
		want bool
	}{
		{"", false},
		{"   ", false},
		{"\t\n", false},
		{testAPIKey, true},
		{"  " + testAPIKey + "  ", true},
	}
	for _, tc := range cases {
		if got := (AIConfig{APIKey: tc.key}).Enabled(); got != tc.want {
			t.Errorf("Enabled() with key %q = %v, want %v", tc.key, got, tc.want)
		}
	}
}

func TestConfig_FormatDoesNotLeakAPIKey(t *testing.T) {
	clearAIEnv(t)
	t.Setenv("AI_API_KEY", testAPIKey)
	t.Setenv("AI_MODEL", "gpt-test")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	outputs := map[string]string{
		"cfg %v":     fmt.Sprintf("%v", cfg),
		"cfg %+v":    fmt.Sprintf("%+v", cfg),
		"cfg %#v":    fmt.Sprintf("%#v", cfg),
		"cfg Sprint": fmt.Sprint(cfg),
		"ai %v":      fmt.Sprintf("%v", cfg.AI),
		"ai %+v":     fmt.Sprintf("%+v", cfg.AI),
		"ai %#v":     fmt.Sprintf("%#v", cfg.AI),
		"ai %s":      fmt.Sprintf("%s", cfg.AI),
		"ai String":  cfg.AI.String(),
		"ai pointer": fmt.Sprintf("%+v", &cfg.AI),
	}
	for name, out := range outputs {
		if strings.Contains(out, testAPIKey) {
			t.Errorf("%s leaks API key: %q", name, out)
		}
	}
	if !strings.Contains(outputs["cfg %+v"], "[REDACTED]") {
		t.Errorf("cfg %%+v = %q, want masked key marker", outputs["cfg %+v"])
	}
	if !strings.Contains(outputs["cfg %+v"], "gpt-test") {
		t.Errorf("cfg %%+v = %q, want model to be visible", outputs["cfg %+v"])
	}
}

func TestMust_AlertCheckInterval(t *testing.T) {
	t.Run("default when unset", func(t *testing.T) {
		clearAIEnv(t)
		t.Setenv("NO_REPLY_CHECK_INTERVAL", "")
		t.Setenv("ALERT_CHECK_INTERVAL", "")
		cfg := Must()
		if cfg.Alerts.CheckInterval != DefaultAlertCheckInterval {
			t.Fatalf("expected %s, got %s", DefaultAlertCheckInterval, cfg.Alerts.CheckInterval)
		}
	})

	t.Run("prefers NO_REPLY_CHECK_INTERVAL with trim", func(t *testing.T) {
		clearAIEnv(t)
		t.Setenv("NO_REPLY_CHECK_INTERVAL", " 45s ")
		t.Setenv("ALERT_CHECK_INTERVAL", "15s")
		cfg := Must()
		if cfg.Alerts.CheckInterval != 45*time.Second {
			t.Fatalf("expected 45s, got %s", cfg.Alerts.CheckInterval)
		}
	})

	t.Run("custom positive duration via ALERT_CHECK_INTERVAL fallback", func(t *testing.T) {
		clearAIEnv(t)
		t.Setenv("NO_REPLY_CHECK_INTERVAL", "")
		t.Setenv("ALERT_CHECK_INTERVAL", " 15s ")
		cfg := Must()
		if cfg.Alerts.CheckInterval != 15*time.Second {
			t.Fatalf("expected 15s, got %s", cfg.Alerts.CheckInterval)
		}
	})

	t.Run("invalid or non-positive falls back to default", func(t *testing.T) {
		for _, val := range []string{"invalid", "0s", "-5s"} {
			clearAIEnv(t)
			t.Setenv("NO_REPLY_CHECK_INTERVAL", "")
			t.Setenv("ALERT_CHECK_INTERVAL", val)
			cfg := Must()
			if cfg.Alerts.CheckInterval != DefaultAlertCheckInterval {
				t.Fatalf("for %q expected default %s, got %s", val, DefaultAlertCheckInterval, cfg.Alerts.CheckInterval)
			}
		}
	})
}

func TestConfig_FormatDoesNotLeakDBOrTelegramSecrets(t *testing.T) {
	clearAIEnv(t)
	t.Setenv("DB_PASSWORD", "super-secret-db-pass")
	t.Setenv("TELEGRAM_API_HASH", "super-secret-tg-hash")
	t.Setenv("TELEGRAM_PROXY", "http://proxyuser:proxypass@127.0.0.1:8080")
	t.Setenv("USE_PROXY", "true")
	t.Setenv("TELEGRAM_SESSION_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	for _, out := range []string{
		fmt.Sprintf("%v", cfg),
		fmt.Sprintf("%+v", cfg),
		fmt.Sprintf("%#v", cfg),
		cfg.DB.String(),
		cfg.Telegram.String(),
	} {
		for _, secret := range []string{"super-secret-db-pass", "super-secret-tg-hash", "proxypass"} {
			if strings.Contains(out, secret) {
				t.Errorf("formatted config leaks %q: %s", secret, out)
			}
		}
	}

	// CRIT-05: typo without colon in scheme must still redact credentials.
	if got := maskProxyURL("http//user:topsecret@proxy.local:8080"); got != "[REDACTED]" || strings.Contains(got, "topsecret") {
		t.Fatalf("expected [REDACTED] for malformed scheme proxy URL, got %q", got)
	}

	// HIGH-01: special characters in DB password must be URL-encoded in DSN.
	dsn := (DBConfig{Host: "localhost", Port: "5432", User: "u", Password: "p@ss?w#rd", Name: "db", SSLMode: "disable"}).DSN()
	if !strings.Contains(dsn, "p%40ss%3Fw%23rd") {
		t.Fatalf("expected URL-encoded password in DSN, got %q", dsn)
	}
}

// --- поиск по сообщениям (RFC 09) ---

const (
	testSearchPassword = "os-secret-password-456"
	testEmbeddingKey   = "sk-embed-secret-789"
)

func TestLoad_SearchDefaults(t *testing.T) {
	clearAIEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	wantSearch := SearchConfig{Index: "telecorp_messages"}
	if cfg.Search != wantSearch {
		t.Fatalf("Search defaults = %v, want %v", cfg.Search, wantSearch)
	}
	if cfg.Search.Enabled() {
		t.Fatal("Search.Enabled() = true without OPENSEARCH_URL")
	}
	wantEmbedding := EmbeddingConfig{
		BaseURL:    "http://127.0.0.1:11434/v1",
		APIKey:     "local",
		Model:      "bge-m3",
		Dimensions: 1024,
	}
	if cfg.Embedding != wantEmbedding {
		t.Fatalf("Embedding defaults = %v, want %v", cfg.Embedding, wantEmbedding)
	}
	if !cfg.Embedding.Enabled() {
		t.Fatal("local embedding provider disabled")
	}
}

func TestLoad_SearchValues(t *testing.T) {
	clearAIEnv(t)
	t.Setenv("OPENSEARCH_URL", " http://localhost:9200 ")
	t.Setenv("OPENSEARCH_USERNAME", " admin ")
	t.Setenv("OPENSEARCH_PASSWORD", testSearchPassword)
	t.Setenv("OPENSEARCH_INDEX", " custom_messages ")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := SearchConfig{
		URL:      "http://localhost:9200",
		Username: "admin",
		Password: testSearchPassword,
		Index:    "custom_messages",
	}
	if cfg.Search != want {
		t.Fatalf("Search = %v, want %v", cfg.Search, want)
	}
	if !cfg.Search.Enabled() {
		t.Fatal("Search.Enabled() = false with OPENSEARCH_URL set")
	}
}

func TestLoad_SearchIndexBlankUsesDefault(t *testing.T) {
	clearAIEnv(t)
	t.Setenv("OPENSEARCH_INDEX", "   ")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Search.Index != DefaultOpenSearchIndex {
		t.Fatalf("Index = %q, want %q", cfg.Search.Index, DefaultOpenSearchIndex)
	}
}

func TestLoad_EmbeddingProviderIsolation(t *testing.T) {
	const ai = "https://llm.example.com/v1"
	const remote = "https://embedding.example.com/v1"
	for _, tc := range []struct {
		name, model, url, key, dims string
		want                        EmbeddingConfig
	}{
		{"AI only", "", "", "", "", EmbeddingConfig{DefaultEmbeddingBaseURL, "local", "bge-m3", 1024}},
		{"explicit local model", " bge-m3:latest ", "", "", "", EmbeddingConfig{DefaultEmbeddingBaseURL, "local", "bge-m3:latest", 1024}},
		{"local override", "other", "http://localhost:11434/v1/", "", "384", EmbeddingConfig{"http://localhost:11434/v1/", "local", "other", 384}},
		{"legacy OpenAI model", "text-embedding-3-small", "", "", "", EmbeddingConfig{ai, testAPIKey, "text-embedding-3-small", 1536}},
		{"same endpoint", "custom", ai + "/", "", "768", EmbeddingConfig{ai + "/", testAPIKey, "custom", 768}},
		{"different endpoint", "text-embedding-3-small", remote, "", "", EmbeddingConfig{remote, "", "text-embedding-3-small", 1536}},
		{"different path", "", ai + "/other", "", "", EmbeddingConfig{ai + "/other", "", "bge-m3", 1024}},
		{"custom credentials", "custom", remote, testEmbeddingKey, "384", EmbeddingConfig{remote, testEmbeddingKey, "custom", 384}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearAIEnv(t)
			t.Setenv("OPENSEARCH_URL", "http://localhost:9200")
			t.Setenv("AI_API_BASE_URL", ai)
			t.Setenv("AI_API_KEY", testAPIKey)
			t.Setenv("EMBEDDING_MODEL", tc.model)
			t.Setenv("EMBEDDING_API_BASE_URL", tc.url)
			t.Setenv("EMBEDDING_API_KEY", tc.key)
			t.Setenv("EMBEDDING_DIMENSIONS", tc.dims)
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Embedding != tc.want || cfg.Embedding.Enabled() != (tc.want.APIKey != "") {
				t.Fatalf("Embedding = %v, want %v", cfg.Embedding, tc.want)
			}
		})
	}
}

func TestLoad_EmbeddingBlankAIBaseURLUsesDefault(t *testing.T) {
	clearAIEnv(t)
	t.Setenv("AI_API_BASE_URL", "   ")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Embedding.BaseURL != DefaultEmbeddingBaseURL {
		t.Fatalf("Embedding.BaseURL = %q, want %q", cfg.Embedding.BaseURL, DefaultEmbeddingBaseURL)
	}
}

func TestLoad_EmbeddingExplicitOverridesAI(t *testing.T) {
	clearAIEnv(t)
	t.Setenv("AI_API_BASE_URL", "https://llm.example.com/v1")
	t.Setenv("AI_API_KEY", testAPIKey)
	t.Setenv("EMBEDDING_API_BASE_URL", " http://127.0.0.1:11434/v1 ")
	t.Setenv("EMBEDDING_API_KEY", " "+testEmbeddingKey+" ")
	t.Setenv("EMBEDDING_MODEL", " bge-m3 ")
	t.Setenv("EMBEDDING_DIMENSIONS", " 1024 ")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := EmbeddingConfig{
		BaseURL:    "http://127.0.0.1:11434/v1",
		APIKey:     testEmbeddingKey,
		Model:      "bge-m3",
		Dimensions: 1024,
	}
	if cfg.Embedding != want {
		t.Fatalf("Embedding = %v, want %v", cfg.Embedding, want)
	}
	if cfg.AI.BaseURL != "https://llm.example.com/v1" || cfg.AI.APIKey != testAPIKey {
		t.Fatalf("EMBEDDING_* must not change AI config, got %v", cfg.AI)
	}
}

func TestLoad_EmbeddingModelNone(t *testing.T) {
	for _, value := range []string{"none", " NONE ", "None"} {
		t.Run(value, func(t *testing.T) {
			clearAIEnv(t)
			t.Setenv("AI_API_KEY", testAPIKey)
			t.Setenv("EMBEDDING_MODEL", value)

			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.Embedding.Model != EmbeddingModelDisabled {
				t.Fatalf("Model = %q, want %q", cfg.Embedding.Model, EmbeddingModelDisabled)
			}
			if cfg.Embedding.Enabled() {
				t.Fatal("Embedding.Enabled() = true with EMBEDDING_MODEL=none")
			}
		})
	}
}

func TestLoad_EmbeddingDimensionsBounds(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int
	}{
		{"1", 1},
		{"4096", 4096},
		{" 1024 ", 1024},
	} {
		t.Run("valid "+tc.value, func(t *testing.T) {
			clearAIEnv(t)
			t.Setenv("EMBEDDING_DIMENSIONS", tc.value)

			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.Embedding.Dimensions != tc.want {
				t.Fatalf("Dimensions = %d, want %d", cfg.Embedding.Dimensions, tc.want)
			}
		})
	}
	for _, value := range []string{"0", "-1", "4097", "99999", "abc", "1.5", "1536d"} {
		t.Run("invalid "+value, func(t *testing.T) {
			clearAIEnv(t)
			t.Setenv("EMBEDDING_API_KEY", testEmbeddingKey)
			t.Setenv("EMBEDDING_DIMENSIONS", value)

			_, err := Load()
			if err == nil {
				t.Fatalf("Load() error = nil, want error for EMBEDDING_DIMENSIONS=%q", value)
			}
			msg := err.Error()
			if !strings.Contains(msg, "EMBEDDING_DIMENSIONS") {
				t.Errorf("error %q does not mention EMBEDDING_DIMENSIONS", msg)
			}
			if strings.Contains(msg, testEmbeddingKey) {
				t.Errorf("error leaks API key: %q", msg)
			}
		})
	}
}

func TestSearchConfig_Enabled(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"", false},
		{"   ", false},
		{"http://localhost:9200", true},
	} {
		if got := (SearchConfig{URL: tc.url}).Enabled(); got != tc.want {
			t.Errorf("Enabled() with URL %q = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestEmbeddingConfig_Enabled(t *testing.T) {
	for _, tc := range []struct {
		key   string
		model string
		want  bool
	}{
		{"", DefaultEmbeddingModel, false},
		{"   ", DefaultEmbeddingModel, false},
		{testEmbeddingKey, DefaultEmbeddingModel, true},
		{testEmbeddingKey, "bge-m3", true},
		{testEmbeddingKey, "none", false},
		{testEmbeddingKey, " NoNe ", false},
		{testEmbeddingKey, "", false},
		{testEmbeddingKey, "  ", false},
	} {
		if got := (EmbeddingConfig{APIKey: tc.key, Model: tc.model}).Enabled(); got != tc.want {
			t.Errorf("Enabled() with model %q = %v, want %v", tc.model, got, tc.want)
		}
	}
}

func TestConfig_FormatDoesNotLeakSearchSecrets(t *testing.T) {
	clearAIEnv(t)
	t.Setenv("OPENSEARCH_URL", "https://urluser:urlsecret@search.example.com:9200")
	t.Setenv("OPENSEARCH_USERNAME", "admin")
	t.Setenv("OPENSEARCH_PASSWORD", testSearchPassword)
	t.Setenv("EMBEDDING_API_BASE_URL", "https://embuser:embsecret@embed.example.com/v1")
	t.Setenv("EMBEDDING_API_KEY", testEmbeddingKey)
	t.Setenv("EMBEDDING_MODEL", "bge-m3")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	outputs := map[string]string{
		"cfg %v":            fmt.Sprintf("%v", cfg),
		"cfg %+v":           fmt.Sprintf("%+v", cfg),
		"cfg %#v":           fmt.Sprintf("%#v", cfg),
		"search %v":         fmt.Sprintf("%v", cfg.Search),
		"search %#v":        fmt.Sprintf("%#v", cfg.Search),
		"search pointer":    fmt.Sprintf("%+v", &cfg.Search),
		"search String":     cfg.Search.String(),
		"embedding %v":      fmt.Sprintf("%v", cfg.Embedding),
		"embedding %#v":     fmt.Sprintf("%#v", cfg.Embedding),
		"embedding pointer": fmt.Sprintf("%+v", &cfg.Embedding),
		"embedding String":  cfg.Embedding.String(),
	}
	for name, out := range outputs {
		for _, secret := range []string{testSearchPassword, testEmbeddingKey, "urlsecret", "embsecret"} {
			if strings.Contains(out, secret) {
				t.Errorf("%s leaks %q: %s", name, secret, out)
			}
		}
	}
	for _, visible := range []string{"search.example.com:9200", "embed.example.com", "admin", "bge-m3", "[REDACTED]"} {
		if !strings.Contains(outputs["cfg %+v"], visible) {
			t.Errorf("cfg %%+v = %q, want %q to be visible", outputs["cfg %+v"], visible)
		}
	}
}
