package opensearch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

// Все тесты пакета используют только loopback httptest.Server или заведомо закрытый
// локальный адрес; OpenSearch, внешняя сеть и БД не нужны.

const (
	testUsername = "indexer"
	testPassword = "OS-PASSWORD-SECRET-91c2"
	testModel    = "text-embedding-3-small"
	testDims     = 3
	testTimeout  = 5 * time.Second
	// testVectorIndex — имя индекса клиента newTestClient с настройками по умолчанию.
	testVectorIndex = "telecorp_messages-text-embedding-3-small-3"

	// Маркеры, которые не должны попадать в тексты ошибок.
	queryMarker  = "QUERY-TEXT-MARKER-3b7e"
	textMarker   = "MESSAGE-TEXT-MARKER-a41f"
	serverMarker = "SERVER-BODY-MARKER-0c5d"
)

type recordedRequest struct {
	Method        string
	Path          string
	ContentType   string
	Accept        string
	Authorization string
	Body          []byte
}

type fakeServer struct {
	srv      *httptest.Server
	mu       sync.Mutex
	requests []recordedRequest
}

// newFakeServer поднимает httptest.Server, который сохраняет каждый запрос до ответа handler.
func newFakeServer(t *testing.T, handler http.HandlerFunc) *fakeServer {
	t.Helper()
	s := &fakeServer{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("fake server: read request body: %v", err)
		}
		s.mu.Lock()
		s.requests = append(s.requests, recordedRequest{
			Method:        r.Method,
			Path:          r.URL.Path,
			ContentType:   r.Header.Get("Content-Type"),
			Accept:        r.Header.Get("Accept"),
			Authorization: r.Header.Get("Authorization"),
			Body:          body,
		})
		s.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *fakeServer) recorded() []recordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recordedRequest(nil), s.requests...)
}

func (s *fakeServer) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

// onlyRequest возвращает единственный запрос к серверу.
func (s *fakeServer) onlyRequest(t *testing.T) recordedRequest {
	t.Helper()
	reqs := s.recorded()
	if len(reqs) != 1 {
		t.Fatalf("server received %d requests, want 1", len(reqs))
	}
	return reqs[0]
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

type response struct {
	status int
	body   string
}

// routes отвечает по ключу "METHOD /path"; неизвестный маршрут — ошибка теста и 418.
func routes(t *testing.T, table map[string]response) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp, ok := table[r.Method+" "+r.URL.Path]
		if !ok {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			resp = response{status: http.StatusTeapot}
		}
		reply(resp.status, resp.body)(w, r)
	}
}

func testConfig(url string) Config {
	return Config{
		URL:            url,
		Username:       testUsername,
		Password:       testPassword,
		EmbeddingModel: testModel,
		Dimensions:     testDims,
		Timeout:        testTimeout,
	}
}

func newTestClient(t *testing.T, url string, mutate func(*Config)) *Client {
	t.Helper()
	cfg := testConfig(url)
	if mutate != nil {
		mutate(&cfg)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func textOnly(cfg *Config) { cfg.EmbeddingModel = "" }

// decodeJSON разбирает JSON с json.Number, чтобы сравнение чисел было точным.
func decodeJSON(t *testing.T, data []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode JSON %q: %v", data, err)
	}
	return v
}

// assertJSONEqual сравнивает JSON структурно: те же ключи, значения и порядок массивов.
func assertJSONEqual(t *testing.T, got []byte, want string) {
	t.Helper()
	g, w := decodeJSON(t, got), decodeJSON(t, []byte(want))
	if !reflect.DeepEqual(g, w) {
		t.Errorf("JSON mismatch\n got: %s\nwant: %s", got, want)
	}
}

// assertClass проверяет, что err относится ровно к одному из классов доменных ошибок.
func assertClass(t *testing.T, err, want error) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %v, got nil", want)
	}
	for _, class := range []error{domain.ErrUnavailable, domain.ErrBadGateway, domain.ErrValidation} {
		if got := errors.Is(err, class); got != (class == want) {
			t.Errorf("errors.Is(err, %q) = %v, want %v (err: %v)", class, got, class == want, err)
		}
	}
	assertNoLeak(t, err)
}

// assertNoLeak: ни пароль, ни тексты запросов и сообщений, ни тело ответа не попадают в ошибку.
func assertNoLeak(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	msg := err.Error()
	for _, secret := range []string{testPassword, queryMarker, textMarker, serverMarker} {
		if strings.Contains(msg, secret) {
			t.Errorf("error text leaks %q: %q", secret, msg)
		}
	}
}

// --- New и имя индекса ---

func TestNew_Valid(t *testing.T) {
	tests := []struct {
		name        string
		url         string
		wantBaseURL string
	}{
		{"trailing slash trimmed", "http://127.0.0.1:9200/", "http://127.0.0.1:9200"},
		{"path prefix kept", " HTTPS://os.local:9200/proxy/os// ", "https://os.local:9200/proxy/os"},
		{"empty fragment dropped", "http://os.local:9200#", "http://os.local:9200"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := New(Config{URL: tt.url, Username: " " + testUsername + " ", Password: testPassword, Timeout: time.Second})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if c.baseURL != tt.wantBaseURL {
				t.Errorf("baseURL = %q, want %q", c.baseURL, tt.wantBaseURL)
			}
			if c.username != testUsername || c.password != testPassword {
				t.Errorf("credentials not kept: username=%q", c.username)
			}
			if c.httpClient.Timeout != time.Second {
				t.Errorf("http timeout = %s, want 1s", c.httpClient.Timeout)
			}
			if c.IndexName() != DefaultIndexPrefix+"-text" || c.VectorsEnabled() {
				t.Errorf("index = %q, vectors = %v; want text-only default index", c.IndexName(), c.VectorsEnabled())
			}
		})
	}
}

func TestNew_IndexNames(t *testing.T) {
	suffix := func(model string) string {
		hash := sha256.Sum256([]byte(model))
		return fmt.Sprintf("_%x", hash[:16])
	}
	tests := []struct {
		name        string
		prefix      string
		model       string
		dims        int
		wantIndex   string
		wantVectors bool
	}{
		{"vllm bge-m3", "", "BAAI/bge-m3", 1024, "telecorp_messages-baai-bge-m3" + suffix("BAAI/bge-m3") + "-1024", true},
		{"openai default", "", "text-embedding-3-small", 1536, "telecorp_messages-text-embedding-3-small-1536", true},
		{"ollama bge-m3", "", "bge-m3", 1024, "telecorp_messages-bge-m3-1024", true},
		{"tag and dots", "", "nomic-embed-text:v1.5", 768, "telecorp_messages-nomic-embed-text-v1-5" + suffix("nomic-embed-text:v1.5") + "-768", true},
		{"non-latin and repeated separators", "", "  --Модель_X__v2--  ", 8, "telecorp_messages-x-v2" + suffix("--Модель_X__v2--") + "-8", true},
		{"custom prefix", "acme_msgs", "bge-m3", 1024, "acme_msgs-bge-m3-1024", true},
		{"vectors disabled", "", "", 0, "telecorp_messages-text", false},
		{"blank model disables vectors and ignores dimensions", " acme ", "  ", 99999, "acme-text", false},
		{"longest prefix", strings.Repeat("a", 250), "", 0, strings.Repeat("a", 250) + "-text", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := New(Config{URL: "http://127.0.0.1:9200", IndexPrefix: tt.prefix, EmbeddingModel: tt.model, Dimensions: tt.dims, Timeout: time.Second})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if got := c.IndexName(); got != tt.wantIndex {
				t.Errorf("IndexName() = %q, want %q", got, tt.wantIndex)
			}
			if got := c.VectorsEnabled(); got != tt.wantVectors {
				t.Errorf("VectorsEnabled() = %v, want %v", got, tt.wantVectors)
			}
		})
	}
}

func TestModelIndexIdentity(t *testing.T) {
	names := make(map[string]string)
	for _, model := range []string{"acme/mini", "acme-mini", "ACME/mini", "acme_mini", "acme--mini", "acme-Mini"} {
		c := newTestClient(t, "http://127.0.0.1:9200", func(cfg *Config) { cfg.EmbeddingModel = model })
		if previous, ok := names[c.IndexName()]; ok {
			t.Errorf("models %q and %q share index %q", previous, model, c.IndexName())
		}
		names[c.IndexName()] = model
	}
}

func TestNew_Invalid(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{"empty URL", func(c *Config) { c.URL = " " }},
		{"unsupported scheme", func(c *Config) { c.URL = "ftp://os.local:9200" }},
		{"no scheme", func(c *Config) { c.URL = "os.local:9200" }},
		{"no host", func(c *Config) { c.URL = "http:///path" }},
		{"unparsable", func(c *Config) { c.URL = "http://[::1" }},
		{"credentials in URL", func(c *Config) { c.URL = "http://admin:" + testPassword + "@os.local:9200" }},
		{"query in URL", func(c *Config) { c.URL = "http://os.local:9200/?password=" + testPassword }},
		{"empty query in URL", func(c *Config) { c.URL = "http://os.local:9200/?" }},
		{"fragment in URL", func(c *Config) { c.URL = "http://os.local:9200/#" + testPassword }},
		{"username with colon", func(c *Config) { c.Username = "admin:" + testPassword }},
		{"password without username", func(c *Config) { c.Username = " " }},
		{"zero timeout", func(c *Config) { c.Timeout = 0 }},
		{"negative timeout", func(c *Config) { c.Timeout = -time.Second }},
		{"uppercase prefix", func(c *Config) { c.IndexPrefix = "Telecorp" }},
		{"prefix with dot", func(c *Config) { c.IndexPrefix = "tele.corp" }},
		{"prefix with slash", func(c *Config) { c.IndexPrefix = "tele/corp" }},
		{"prefix with space", func(c *Config) { c.IndexPrefix = "tele corp" }},
		{"prefix starts with dash", func(c *Config) { c.IndexPrefix = "-telecorp" }},
		{"prefix starts with underscore", func(c *Config) { c.IndexPrefix = "_telecorp" }},
		{"prefix starts with plus", func(c *Config) { c.IndexPrefix = "+telecorp" }},
		{"zero dimensions", func(c *Config) { c.Dimensions = 0 }},
		{"negative dimensions", func(c *Config) { c.Dimensions = -1 }},
		{"too many dimensions", func(c *Config) { c.Dimensions = MaxDimensions + 1 }},
		{"model without slug characters", func(c *Config) { c.EmbeddingModel = "///" }},
		{"digest would overflow index name", func(c *Config) {
			c.IndexPrefix = strings.Repeat("a", 230)
			c.EmbeddingModel = "acme/mini"
		}},
		{"index name too long", func(c *Config) {
			c.IndexPrefix = strings.Repeat("a", 251)
			c.EmbeddingModel = ""
		}},
		{"vector index name too long", func(c *Config) { c.IndexPrefix = strings.Repeat("a", 240) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := testConfig("http://127.0.0.1:9200")
			tt.mutate(&cfg)
			c, err := New(cfg)
			if err == nil {
				t.Fatalf("New succeeded, want error (index %q)", c.IndexName())
			}
			if c != nil {
				t.Error("New returned non-nil client with error")
			}
			if strings.Contains(err.Error(), testPassword) {
				t.Errorf("error text leaks password: %q", err.Error())
			}
		})
	}
}

// RFC 09: пароль маскируется в String() и логах.
func TestConfigAndClient_DoNotExposePassword(t *testing.T) {
	cfg := testConfig("http://admin:" + testPassword + "@os.local:9200/os?token=" + testPassword + "#" + testPassword)
	valid := testConfig("http://os.local:9200/os")
	c, err := New(valid)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	logger.Info("search config", "config", cfg, "config_ptr", &cfg, "client", c, "client_value", *c)
	textLogs := &bytes.Buffer{}
	slog.New(slog.NewTextHandler(textLogs, nil)).Info("search config", "config", cfg, "client", c)

	outputs := map[string]string{
		"Config %v":       fmt.Sprintf("%v", cfg),
		"Config %+v":      fmt.Sprintf("%+v", cfg),
		"Config %#v":      fmt.Sprintf("%#v", cfg),
		"Config %s":       cfg.String(),
		"*Config %v":      fmt.Sprintf("%v", &cfg),
		"*Client %v":      fmt.Sprintf("%v", c),
		"*Client %+v":     fmt.Sprintf("%+v", c),
		"*Client %#v":     fmt.Sprintf("%#v", c),
		"Client %+v":      fmt.Sprintf("%+v", *c),
		"slog JSON":       logs.String(),
		"slog text":       textLogs.String(),
		"valid Config %v": fmt.Sprintf("%v", valid),
	}
	for name, out := range outputs {
		if strings.Contains(out, testPassword) {
			t.Errorf("%s leaks password: %s", name, out)
		}
	}
	if !strings.Contains(cfg.String(), `Password: "***"`) {
		t.Errorf("Config.String() must show masked password: %s", cfg.String())
	}
	if !strings.Contains(cfg.String(), `"http://os.local:9200/os"`) {
		t.Errorf("Config.String() must keep scheme, host and path: %s", cfg.String())
	}
	if s := c.String(); !strings.Contains(s, testVectorIndex) || !strings.Contains(s, "auth: basic") {
		t.Errorf("Client.String() = %s, want index and auth mode", s)
	}
}

// --- Basic auth ---

func TestBasicAuthHeader(t *testing.T) {
	t.Run("with username", func(t *testing.T) {
		s := newFakeServer(t, reply(http.StatusOK, ""))
		c := newTestClient(t, s.srv.URL, nil)
		if err := c.EnsureIndex(context.Background()); err != nil {
			t.Fatalf("EnsureIndex: %v", err)
		}
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte(testUsername+":"+testPassword))
		if got := s.onlyRequest(t).Authorization; got != want {
			t.Error("Authorization header is not basic auth with configured credentials")
		}
	})
	t.Run("without username", func(t *testing.T) {
		s := newFakeServer(t, reply(http.StatusOK, ""))
		c := newTestClient(t, s.srv.URL, func(cfg *Config) {
			cfg.Username = ""
			cfg.Password = ""
		})
		if err := c.EnsureIndex(context.Background()); err != nil {
			t.Fatalf("EnsureIndex: %v", err)
		}
		if got := s.onlyRequest(t).Authorization; got != "" {
			t.Errorf("Authorization header = %q, want none", got)
		}
	})
	t.Run("rejected credentials do not leak password", func(t *testing.T) {
		s := newFakeServer(t, reply(http.StatusUnauthorized, `{"error":"bad password `+testPassword+` `+serverMarker+`"}`))
		c := newTestClient(t, s.srv.URL, nil)
		err := c.EnsureIndex(context.Background())
		assertClass(t, err, domain.ErrBadGateway)
	})
}

// --- Транспорт: таймауты, отмена, сетевые ошибки, redirect, размер ответа ---

// newBlockingServer поднимает сервер, обработчик которого ждёт отмены запроса клиентом
// или закрытия release в t.Cleanup (выполняется раньше srv.Close), чтобы под -race
// не оставалось висящих горутин.
func newBlockingServer(t *testing.T, flushHeaders bool) *fakeServer {
	t.Helper()
	release := make(chan struct{})
	s := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		if flushHeaders {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"hits":{"hits":[`)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	t.Cleanup(func() { close(release) })
	return s
}

func testFilter() domain.MessageSearchFilter {
	return domain.MessageSearchFilter{CompanyID: 7}
}

func TestTransport_ClientTimeoutIsUnavailable(t *testing.T) {
	for _, flush := range []bool{false, true} {
		t.Run(fmt.Sprintf("flush headers %v", flush), func(t *testing.T) {
			s := newBlockingServer(t, flush)
			c := newTestClient(t, s.srv.URL, func(cfg *Config) { cfg.Timeout = 50 * time.Millisecond })

			hits, err := c.SearchFulltext(context.Background(), queryMarker, testFilter(), 10)
			if hits != nil {
				t.Error("hits must be nil on error")
			}
			assertClass(t, err, domain.ErrUnavailable)
		})
	}
}

func TestTransport_ContextDeadlineIsUnavailable(t *testing.T) {
	s := newBlockingServer(t, false)
	c := newTestClient(t, s.srv.URL, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := c.IndexDocuments(ctx, []domain.SearchDocument{{MessageID: 1, CompanyID: 7, Text: textMarker}})
	assertClass(t, err, domain.ErrUnavailable)
}

func TestTransport_ContextCanceledIsUnavailable(t *testing.T) {
	s := newFakeServer(t, reply(http.StatusOK, `{"hits":{"hits":[]}}`))
	c := newTestClient(t, s.srv.URL, nil)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.SearchVector(ctx, []float32{1, 0, 0}, testFilter(), 10)
	assertClass(t, err, domain.ErrUnavailable)
	if n := s.calls(); n != 0 {
		t.Errorf("server called %d times, want 0", n)
	}
}

func TestTransport_ConnectionRefusedIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := srv.URL
	srv.Close() // адрес на loopback заведомо закрыт

	c := newTestClient(t, closedURL, nil)
	assertClass(t, c.EnsureIndex(context.Background()), domain.ErrUnavailable)
}

func TestTransport_ConnectionDroppedIsUnavailable(t *testing.T) {
	s := newFakeServer(t, func(w http.ResponseWriter, _ *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("response writer does not support hijacking")
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 4096\r\n\r\n" +
			`{"hits":{"hits":[{"_id":"` + serverMarker)
		_ = buf.Flush()
	})
	c := newTestClient(t, s.srv.URL, nil)

	_, err := c.SearchFulltext(context.Background(), queryMarker, testFilter(), 10)
	assertClass(t, err, domain.ErrUnavailable)
}

func TestTransport_RedirectNotFollowed(t *testing.T) {
	target := newFakeServer(t, reply(http.StatusOK, `{"hits":{"hits":[]}}`))
	s := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.srv.URL+r.URL.Path, http.StatusTemporaryRedirect)
	})
	c := newTestClient(t, s.srv.URL, nil)

	_, err := c.SearchFulltext(context.Background(), queryMarker, testFilter(), 10)
	assertClass(t, err, domain.ErrBadGateway)
	assertClass(t, c.EnsureIndex(context.Background()), domain.ErrBadGateway)
	if n := target.calls(); n != 0 {
		t.Errorf("redirect target called %d times, want 0 (credentials must not be forwarded)", n)
	}
}

func TestTransport_OversizedResponseIsBadGateway(t *testing.T) {
	body := `{"hits":{"hits":[]},"padding":"` + strings.Repeat("x", maxResponseBytes) + `"}`
	s := newFakeServer(t, reply(http.StatusOK, body))
	c := newTestClient(t, s.srv.URL, nil)

	_, err := c.SearchFulltext(context.Background(), queryMarker, testFilter(), 10)
	assertClass(t, err, domain.ErrBadGateway)
}
