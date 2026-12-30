package handler_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/usecase"
)

// Существующие тесты хендлеров логи не проверяют: их access-log уходит в никуда
// и не шумит в выводе go test -v. Тесты наблюдаемости задают свой логгер через SetLogger.
func init() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(io.Discard, nil)))
}

const (
	// obsRemoteIP — адрес из RemoteAddr, который ставит httptest.NewRequest.
	obsRemoteIP = "192.0.2.1"
	// obsRequestID — валидный клиентский идентификатор.
	obsRequestID = "Abc-123_xyz.456"
	// obsMetricsContentType — текстовый формат экспозиции Prometheus.
	obsMetricsContentType = "text/plain; version=0.0.4; charset=utf-8"
)

// syncBuffer — потокобезопасный буфер лога: тест с параллельными запросами пишет в него из многих горутин.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// obsEnv — хендлер с роутером и перехваченным логом запросов.
type obsEnv struct {
	handler *handler.Handler
	router  *gin.Engine
	logs    *syncBuffer
}

func newMockHandler() *handler.Handler {
	return handler.New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
}

func newObsEnv(h *handler.Handler) *obsEnv {
	logs := &syncBuffer{}
	h.SetLogger(slog.New(slog.NewJSONHandler(logs, nil)))
	return &obsEnv{handler: h, router: h.InitRoutes(), logs: logs}
}

func (e *obsEnv) serve(method, target string, headers map[string]string) *httptest.ResponseRecorder {
	return e.serveBody(method, target, nil, headers)
}

func (e *obsEnv) serveBody(method, target string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	return w
}

// registerTestRoutes добавляет служебные маршруты после InitRoutes:
// они получают ту же цепочку middleware, что и настоящие.
func (e *obsEnv) registerTestRoutes() {
	e.router.GET("/test/ok", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})
	e.router.GET("/test/id", func(c *gin.Context) {
		c.String(http.StatusOK, handler.RequestIDFrom(c.Request.Context()))
	})
	e.router.GET("/test/error", func(c *gin.Context) {
		_ = c.Error(errors.New("get chat: sql: no rows in result set"))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
	})
	e.router.GET("/test/panic", func(c *gin.Context) {
		panic("boom secret-value")
	})
}

// logRecords разбирает перехваченный лог: каждая строка должна быть отдельным JSON-объектом.
func (e *obsEnv) logRecords(t *testing.T) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line is not a JSON object: %v\n%s", err, line)
		}
		records = append(records, record)
	}
	return records
}

// findLogRecord возвращает единственную запись лога с сообщением msg.
func (e *obsEnv) findLogRecord(t *testing.T, msg string) map[string]any {
	t.Helper()
	var found []map[string]any
	for _, record := range e.logRecords(t) {
		if record["msg"] == msg {
			found = append(found, record)
		}
	}
	if len(found) != 1 {
		t.Fatalf("expected exactly 1 log record with msg %q, got %d\nlog:\n%s", msg, len(found), e.logs.String())
	}
	return found[0]
}

func requireStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("expected status %d, got %d\nbody: %s", want, w.Code, w.Body.String())
	}
}

func requireJSONBody(t *testing.T, w *httptest.ResponseRecorder, want map[string]any) {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("response is not a JSON object: %v\n%s", err, w.Body.String())
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected response body\n got: %v\nwant: %v", got, want)
	}
}

func requireGeneratedRequestID(t *testing.T, id string) {
	t.Helper()
	if len(id) != 32 {
		t.Fatalf("expected a 32-character request id, got %q", id)
	}
	if _, err := hex.DecodeString(id); err != nil {
		t.Fatalf("request id %q is not hex: %v", id, err)
	}
}

func requireLogField(t *testing.T, record map[string]any, name string, want any) {
	t.Helper()
	if got := record[name]; got != want {
		t.Fatalf("log field %q: got %v, want %v", name, got, want)
	}
}

// --- GET /health ---

func TestHealth_NoChecker_ReturnsOK(t *testing.T) {
	e := newObsEnv(newMockHandler())

	w := e.serve(http.MethodGet, "/health", nil)

	requireStatus(t, w, http.StatusOK)
	requireJSONBody(t, w, map[string]any{"status": "ok"})
}

func TestHealth_CheckerOK_ReturnsDBOK(t *testing.T) {
	e := newObsEnv(newMockHandler())
	var checkerCtx context.Context
	e.handler.SetHealthChecker(func(ctx context.Context) error {
		checkerCtx = ctx
		return nil
	})

	w := e.serve(http.MethodGet, "/health", nil)

	requireStatus(t, w, http.StatusOK)
	requireJSONBody(t, w, map[string]any{"status": "ok", "db": "ok"})
	// Проверяющий получает контекст запроса с request_id.
	requestID := w.Header().Get(handler.RequestIDHeader)
	requireGeneratedRequestID(t, requestID)
	if got := handler.RequestIDFrom(checkerCtx); got != requestID {
		t.Fatalf("checker context request id: got %q, want %q", got, requestID)
	}
	// Access-log успешного /health имеет уровень DEBUG и при уровне по умолчанию не пишется.
	if logs := e.logs.String(); logs != "" {
		t.Fatalf("expected no log records for a healthy /health, got:\n%s", logs)
	}
}

func TestHealth_CheckerError_Returns503WithoutDetails(t *testing.T) {
	const secret = "host=db-internal password=hunter2"
	e := newObsEnv(newMockHandler())
	e.handler.SetHealthChecker(func(context.Context) error {
		return errors.New("ping postgres: failed to connect to " + secret)
	})

	w := e.serve(http.MethodGet, "/health", nil)

	requireStatus(t, w, http.StatusServiceUnavailable)
	requireJSONBody(t, w, map[string]any{"status": "degraded", "db": "unavailable"})
	if strings.Contains(w.Body.String(), secret) {
		t.Fatalf("response leaks the error details: %s", w.Body.String())
	}
	// Неуспешный /health логируется наравне с остальными: причина — только в access-log.
	requestID := w.Header().Get(handler.RequestIDHeader)
	requireGeneratedRequestID(t, requestID)
	record := e.findLogRecord(t, "http request")
	requireLogField(t, record, "level", "ERROR")
	requireLogField(t, record, "route", "/health")
	requireLogField(t, record, "status", float64(http.StatusServiceUnavailable))
	requireLogField(t, record, "client_ip", obsRemoteIP)
	requireLogField(t, record, "request_id", requestID)
	if errMsg, _ := record["error"].(string); !strings.Contains(errMsg, secret) {
		t.Fatalf("access-log must contain the error text, got %q", errMsg)
	}
}

// --- X-Request-ID ---

func TestRequestID_GeneratedWhenAbsent(t *testing.T) {
	e := newObsEnv(newMockHandler())
	e.registerTestRoutes()

	w := e.serve(http.MethodGet, "/test/id", nil)
	requestID := w.Header().Get(handler.RequestIDHeader)
	requireStatus(t, w, http.StatusOK)
	requireGeneratedRequestID(t, requestID)
	// Идентификатор в заголовке тот же, что лежит в контексте запроса.
	if got := w.Body.String(); got != requestID {
		t.Fatalf("context request id: got %q, want %q", got, requestID)
	}

	second := e.serve(http.MethodGet, "/test/id", nil)
	secondID := second.Header().Get(handler.RequestIDHeader)
	requireGeneratedRequestID(t, secondID)
	if secondID == requestID {
		t.Fatalf("two requests got the same generated request id %q", requestID)
	}
}

func TestRequestID_ReusedWhenValid(t *testing.T) {
	for name, id := range map[string]string{
		"mixed":       obsRequestID,
		"max length":  strings.Repeat("a", 64),
		"single char": "1",
	} {
		t.Run(name, func(t *testing.T) {
			e := newObsEnv(newMockHandler())
			e.registerTestRoutes()

			w := e.serve(http.MethodGet, "/test/id", map[string]string{handler.RequestIDHeader: id})

			if got := w.Header().Get(handler.RequestIDHeader); got != id {
				t.Fatalf("response request id: got %q, want %q", got, id)
			}
			if got := w.Body.String(); got != id {
				t.Fatalf("context request id: got %q, want %q", got, id)
			}
		})
	}
}

func TestRequestID_ReplacedWhenInvalid(t *testing.T) {
	invalid := map[string]string{
		"empty":               "",
		"too long":            strings.Repeat("a", 65),
		"space":               "id with space",
		"header injection":    "first\r\nX-Injected: 1",
		"non-ascii":           "идентификатор",
		"quote and backslash": `id"\`,
	}

	for name, value := range invalid {
		t.Run(name, func(t *testing.T) {
			e := newObsEnv(newMockHandler())
			e.registerTestRoutes()

			w := e.serve(http.MethodGet, "/test/id", map[string]string{handler.RequestIDHeader: value})

			requireStatus(t, w, http.StatusOK)
			requestID := w.Header().Get(handler.RequestIDHeader)
			requireGeneratedRequestID(t, requestID)
			if got := w.Body.String(); got != requestID {
				t.Fatalf("context request id: got %q, want %q", got, requestID)
			}
		})
	}
}

func TestRequestID_PresentOn404(t *testing.T) {
	e := newObsEnv(newMockHandler())

	w := e.serve(http.MethodGet, "/no-such-route", map[string]string{handler.RequestIDHeader: obsRequestID})

	requireStatus(t, w, http.StatusNotFound)
	if got := w.Header().Get(handler.RequestIDHeader); got != obsRequestID {
		t.Fatalf("response request id: got %q, want %q", got, obsRequestID)
	}
}

// --- access-log ---

func TestAccessLog_JSONFieldsAndNoQuery(t *testing.T) {
	e := newObsEnv(newMockHandler())

	w := e.serve(http.MethodGet, "/chats?q=secret-term&phone=79991234567", nil)

	requireStatus(t, w, http.StatusOK)
	record := e.findLogRecord(t, "http request")
	want := map[string]any{
		"level":      "INFO",
		"method":     http.MethodGet,
		"route":      "/chats",
		"path":       "/chats",
		"status":     float64(http.StatusOK),
		"client_ip":  obsRemoteIP,
		"request_id": w.Header().Get(handler.RequestIDHeader),
	}
	for name, value := range want {
		requireLogField(t, record, name, value)
	}
	duration, ok := record["duration_ms"].(float64)
	if !ok || duration < 0 {
		t.Fatalf("duration_ms must be a non-negative number, got %v", record["duration_ms"])
	}
	if _, has := record["error"]; has {
		t.Fatalf("successful request must not carry an error field: %v", record)
	}
	// Поисковые и персональные данные из query string не попадают в лог.
	for _, secret := range []string{"secret-term", "79991234567", "?q="} {
		if strings.Contains(e.logs.String(), secret) {
			t.Fatalf("log contains %q:\n%s", secret, e.logs.String())
		}
	}
}

func TestAccessLog_SecretsAreNotLogged(t *testing.T) {
	// Тело с «паролем», токен и поисковый запрос: ничего из этого не должно попасть в лог.
	body := []byte(`{"company_id":1,"employee_id":1,"phone":"+79990000000","username":"@u","password":"hunter2"}`)
	for _, test := range []struct {
		name          string
		authorization string
		status        int
	}{
		{"dev session", "", http.StatusCreated},
		{"invalid bearer", "Bearer secret-token", http.StatusUnauthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := newObsEnv(newMockHandler())
			headers := map[string]string{"X-Api-Key": "secret-key", "Content-Type": "application/json"}
			if test.authorization != "" {
				headers["Authorization"] = test.authorization
			}
			w := e.serveBody(http.MethodPost, "/accounts?q=secret-term", body, headers)
			requireStatus(t, w, test.status)
			record := e.findLogRecord(t, "http request")
			requireLogField(t, record, "method", http.MethodPost)
			requireLogField(t, record, "path", "/accounts")
			for _, secret := range []string{"hunter2", "secret-token", "secret-key", "secret-term", "+79990000000", "Authorization"} {
				if strings.Contains(e.logs.String(), secret) {
					t.Fatalf("log contains %q:\n%s", secret, e.logs.String())
				}
			}
		})
	}
}

func TestAccessLog_ClientIPIgnoresForwardedFor(t *testing.T) {
	e := newObsEnv(newMockHandler())

	e.serve(http.MethodGet, "/chats", map[string]string{
		"X-Forwarded-For": "203.0.113.9",
		"X-Real-IP":       "198.51.100.7",
	})

	// Заголовки клиентского адреса не доверяются: остаётся адрес соединения.
	requireLogField(t, e.findLogRecord(t, "http request"), "client_ip", obsRemoteIP)
}

func TestAccessLog_UnknownRoute(t *testing.T) {
	e := newObsEnv(newMockHandler())

	e.serve(http.MethodGet, "/no-such-route", nil)

	record := e.findLogRecord(t, "http request")
	requireLogField(t, record, "route", "unknown")
	requireLogField(t, record, "path", "/no-such-route")
	requireLogField(t, record, "status", float64(http.StatusNotFound))
	requireLogField(t, record, "level", "WARN")
}

func TestAccessLog_IncludesHandlerError(t *testing.T) {
	e := newObsEnv(newMockHandler())
	e.registerTestRoutes()

	e.serve(http.MethodGet, "/test/error", nil)

	record := e.findLogRecord(t, "http request")
	requireLogField(t, record, "level", "ERROR")
	requireLogField(t, record, "status", float64(http.StatusInternalServerError))
	// Причина 5xx из handleUsecaseError остаётся в логе.
	requireLogField(t, record, "error", "get chat: sql: no rows in result set")
}

func TestAccessLog_RealHandlerError(t *testing.T) {
	e := newObsEnv(newMockHandler())

	// Настоящий маршрут: несуществующее уведомление проходит через handleUsecaseError.
	w := e.serve(http.MethodPost, "/alerts/999999/resolve", nil)

	requireStatus(t, w, http.StatusNotFound)
	record := e.findLogRecord(t, "http request")
	requireLogField(t, record, "route", "/alerts/:id/resolve")
	requireLogField(t, record, "status", float64(http.StatusNotFound))
	if errMsg, _ := record["error"].(string); errMsg == "" {
		t.Fatalf("access-log must carry the cause attached by handleUsecaseError: %v", record)
	}
}

func TestAccessLog_TruncatesLongError(t *testing.T) {
	e := newObsEnv(newMockHandler())
	e.router.GET("/test/long-error", func(c *gin.Context) {
		// 1500 символов «€» занимают 4500 байт; лимит 2048 не кратен трём байтам символа.
		_ = c.Error(errors.New(strings.Repeat("€", 1500)))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
	})

	e.serve(http.MethodGet, "/test/long-error", nil)

	errMsg, _ := e.findLogRecord(t, "http request")["error"].(string)
	// Текст обрезан на границе символа: 682 целых символа и многоточие вместо остатка.
	if want := strings.Repeat("€", 682) + "…"; errMsg != want {
		t.Fatalf("error text must be cut on a rune boundary: got %d bytes, want %d bytes", len(errMsg), len(want))
	}
}

func TestAccessLog_TechnicalRoutesAreNotLogged(t *testing.T) {
	e := newObsEnv(newMockHandler())

	e.serve(http.MethodGet, "/health", nil)
	e.serve(http.MethodGet, "/metrics", nil)

	// Успешные /health и /metrics пишутся на уровне DEBUG и не зашумляют лог.
	if logs := e.logs.String(); logs != "" {
		t.Fatalf("expected no log records for /health and /metrics, got:\n%s", logs)
	}
}

func TestAccessLog_MethodIsBounded(t *testing.T) {
	const distinct = 20
	e := newObsEnv(newMockHandler())
	e.registerTestRoutes()

	for i := range distinct {
		// Маршрут зарегистрирован только для GET: нестандартный метод получает 404,
		// но всё равно проходит через middleware.
		requireStatus(t, e.serve(fmt.Sprintf("M%d", i), "/test/ok", nil), http.StatusNotFound)
	}

	// Нестандартный метод не попадает в лог и метрики как есть: иначе клиент плодит серии.
	for _, record := range e.logRecords(t) {
		requireLogField(t, record, "method", "other")
	}
	body := metricsBody(t, e)
	if want := `telecorp_http_requests_total{method="other",route="unknown",status="404"} ` + strconv.Itoa(distinct) + "\n"; !strings.Contains(body, want) {
		t.Fatalf("metrics output is missing line %q:\n%s", want, body)
	}
	if got := strings.Count(body, `telecorp_http_request_duration_seconds_count{method="other"`); got != 1 {
		t.Fatalf("expected a single duration series for %d distinct methods, got %d:\n%s", distinct, got, body)
	}
}

// --- Recovery ---

func TestRecovery_JSON500AndErrorLog(t *testing.T) {
	e := newObsEnv(newMockHandler())
	e.registerTestRoutes()

	w := e.serve(http.MethodGet, "/test/panic", map[string]string{handler.RequestIDHeader: obsRequestID})

	requireStatus(t, w, http.StatusInternalServerError)
	requireJSONBody(t, w, map[string]any{"error": "internal server error"})
	if strings.Contains(w.Body.String(), "secret-value") {
		t.Fatalf("response leaks the panic value: %s", w.Body.String())
	}
	if got := w.Header().Get(handler.RequestIDHeader); got != obsRequestID {
		t.Fatalf("response request id: got %q, want %q", got, obsRequestID)
	}

	panicRecord := e.findLogRecord(t, "http handler panic")
	requireLogField(t, panicRecord, "level", "ERROR")
	requireLogField(t, panicRecord, "method", http.MethodGet)
	requireLogField(t, panicRecord, "error", "boom secret-value")
	requireLogField(t, panicRecord, "request_id", obsRequestID)
	if stack, _ := panicRecord["stack"].(string); !strings.Contains(stack, "TestRecovery_JSON500AndErrorLog") {
		t.Fatalf("panic log must contain the stack trace, got %q", stack)
	}
	// Паника обработчика попадает и в access-log, и в метрики как ответ 500.
	accessRecord := e.findLogRecord(t, "http request")
	requireLogField(t, accessRecord, "level", "ERROR")
	requireLogField(t, accessRecord, "route", "/test/panic")
	requireLogField(t, accessRecord, "status", float64(http.StatusInternalServerError))
}

func TestRecovery_ConnectionAbortIsNotServerError(t *testing.T) {
	aborts := map[string]func(){
		"broken pipe":    func() { panic(fmt.Errorf("write response: %w", syscall.EPIPE)) },
		"connection off": func() { panic(fmt.Errorf("write response: %w", syscall.ECONNRESET)) },
		"abort handler":  func() { panic(http.ErrAbortHandler) },
	}

	for name, abort := range aborts {
		t.Run(name, func(t *testing.T) {
			e := newObsEnv(newMockHandler())
			e.router.GET("/test/abort", func(c *gin.Context) { abort() })

			w := e.serve(http.MethodGet, "/test/abort", nil)

			// Соединение потеряно или обработчик сам отказался от ответа: это не ошибка сервера.
			if w.Code == http.StatusInternalServerError || strings.Contains(w.Body.String(), "internal server error") {
				t.Fatalf("connection abort must not turn into a 500 response: %d %s", w.Code, w.Body.String())
			}
			abortedRecord := e.findLogRecord(t, "http handler aborted")
			requireLogField(t, abortedRecord, "level", "WARN")
			requireLogField(t, abortedRecord, "method", http.MethodGet)
			if _, hasStack := abortedRecord["stack"]; hasStack {
				t.Fatalf("connection abort must not log a stack trace: %v", abortedRecord)
			}
			if body := metricsBody(t, e); strings.Contains(body, `status_class="5xx"`) {
				t.Fatalf("connection abort must not count as a server error:\n%s", body)
			}
		})
	}
}

func TestRecovery_TruncatesHugePanicValue(t *testing.T) {
	e := newObsEnv(newMockHandler())
	e.router.GET("/test/huge-panic", func(c *gin.Context) {
		panic(strings.Repeat("x", 5000))
	})

	requireStatus(t, e.serve(http.MethodGet, "/test/huge-panic", nil), http.StatusInternalServerError)

	panicValue, _ := e.findLogRecord(t, "http handler panic")["error"].(string)
	if want := strings.Repeat("x", 2048) + "…"; panicValue != want {
		t.Fatalf("panic value must be cut to the log limit: got %d bytes, want %d bytes", len(panicValue), len(want))
	}
}

func TestRecovery_CustomMethodIsLoggedAsOther(t *testing.T) {
	// gin регистрирует маршрут только для метода из заглавных букв.
	const customMethod = "PURGE"

	t.Run("panic", func(t *testing.T) {
		e := newObsEnv(newMockHandler())
		e.router.Handle(customMethod, "/test/panic", func(c *gin.Context) { panic("boom") })

		requireStatus(t, e.serve(customMethod, "/test/panic", nil), http.StatusInternalServerError)

		requireLogField(t, e.findLogRecord(t, "http handler panic"), "method", "other")
	})

	t.Run("aborted connection", func(t *testing.T) {
		e := newObsEnv(newMockHandler())
		e.router.Handle(customMethod, "/test/abort", func(c *gin.Context) {
			panic(fmt.Errorf("write response: %w", syscall.EPIPE))
		})

		e.serve(customMethod, "/test/abort", nil)

		requireLogField(t, e.findLogRecord(t, "http handler aborted"), "method", "other")
	})
}

// --- GET /metrics ---

func metricsBody(t *testing.T, e *obsEnv) string {
	t.Helper()
	w := e.serve(http.MethodGet, "/metrics", nil)
	requireStatus(t, w, http.StatusOK)
	if got := w.Header().Get("Content-Type"); got != obsMetricsContentType {
		t.Fatalf("Content-Type: got %q, want %q", got, obsMetricsContentType)
	}
	return w.Body.String()
}

func TestMetrics_ExpositionFormat(t *testing.T) {
	e := newObsEnv(newMockHandler())
	e.registerTestRoutes()
	e.serve(http.MethodGet, "/test/ok", nil)
	e.serve(http.MethodGet, "/test/ok", nil)

	body := metricsBody(t, e)

	// Сумма длительности зависит от времени: проверяется отдельно от остального вывода.
	sumLine := regexp.MustCompile(`(?m)^telecorp_http_request_duration_seconds_sum\{method="GET",route="/test/ok"\} [0-9.e+-]+$`)
	if !sumLine.MatchString(body) {
		t.Fatalf("duration sum line is missing or malformed:\n%s", body)
	}
	want := strings.Join([]string{
		"# HELP telecorp_http_requests_total HTTP-запросы по методу, шаблону маршрута и статусу ответа.",
		"# TYPE telecorp_http_requests_total counter",
		`telecorp_http_requests_total{method="GET",route="/test/ok",status="200"} 2`,
		"# HELP telecorp_http_request_duration_seconds Суммарное время и число HTTP-запросов по методу и шаблону маршрута.",
		"# TYPE telecorp_http_request_duration_seconds summary",
		`telecorp_http_request_duration_seconds_sum{method="GET",route="/test/ok"} <sum>`,
		`telecorp_http_request_duration_seconds_count{method="GET",route="/test/ok"} 2`,
		"# HELP telecorp_http_errors_total HTTP-ответы со статусом 4xx и 5xx.",
		"# TYPE telecorp_http_errors_total counter",
		"# HELP telecorp_ai_summary_queue_depth Задачи генерации саммари, ожидающие обработки.",
		"# TYPE telecorp_ai_summary_queue_depth gauge",
		"telecorp_ai_summary_queue_depth 0",
		"# HELP telecorp_ai_summary_queue_depth_available Доступность измерения глубины очереди саммари.",
		"# TYPE telecorp_ai_summary_queue_depth_available gauge",
		"telecorp_ai_summary_queue_depth_available 1",
		"# HELP telecorp_telegram_sync_runs_total Запуски плановой синхронизации Telegram по аккаунту.",
		"# TYPE telecorp_telegram_sync_runs_total counter",
		"# HELP telecorp_telegram_sync_last_success_timestamp_seconds Время последнего успешного запуска плановой синхронизации аккаунта (Unix time).",
		"# TYPE telecorp_telegram_sync_last_success_timestamp_seconds gauge",
	}, "\n") + "\n"
	if got := sumLine.ReplaceAllString(body, `telecorp_http_request_duration_seconds_sum{method="GET",route="/test/ok"} <sum>`); got != want {
		t.Fatalf("unexpected metrics output\n got:\n%s\nwant:\n%s", got, want)
	}
}

func TestMetrics_UnknownRouteAndErrors(t *testing.T) {
	e := newObsEnv(newMockHandler())
	e.registerTestRoutes()
	e.serve(http.MethodGet, "/no-such-route", nil)
	e.serve(http.MethodGet, "/test/panic", nil)

	body := metricsBody(t, e)

	for _, line := range []string{
		`telecorp_http_requests_total{method="GET",route="unknown",status="404"} 1`,
		`telecorp_http_requests_total{method="GET",route="/test/panic",status="500"} 1`,
		`telecorp_http_errors_total{status_class="4xx"} 1`,
		`telecorp_http_errors_total{status_class="5xx"} 1`,
	} {
		if !strings.Contains(body, line+"\n") {
			t.Fatalf("metrics output is missing line %q:\n%s", line, body)
		}
	}
}

type metricsQueue struct {
	usecase.SummaryQueueRepository
	depth int
	err   error
}

func (q *metricsQueue) SummaryQueueDepth(context.Context) (int, error) {
	return q.depth, q.err
}

func TestMetrics_QueueDepthRecovery(t *testing.T) {
	uc := usecase.NewChatSummaryUsecase(nil, nil, nil)
	queue := &metricsQueue{}
	uc.SetSummaryQueue(queue, 0)
	e := newObsEnv(handler.New(nil, nil, nil, nil, nil, nil, nil, nil, uc, nil))
	for _, tc := range []struct {
		depth int
		err   error
	}{
		{0, nil},
		{7, errors.New("synthetic queue failure")},
		{0, context.DeadlineExceeded},
		{4, nil},
	} {
		queue.depth, queue.err = tc.depth, tc.err
		body := metricsBody(t, e)
		if tc.err != nil {
			if strings.Contains(body, "telecorp_ai_summary_queue_depth ") ||
				!strings.Contains(body, "telecorp_ai_summary_queue_depth_available 0\n") ||
				strings.Contains(body, tc.err.Error()) ||
				!strings.Contains(body, "# TYPE telecorp_http_requests_total counter") {
				t.Fatalf("unavailable depth should be omitted without losing other metrics:\n%s", body)
			}
		} else if !strings.Contains(body, fmt.Sprintf("telecorp_ai_summary_queue_depth %d\n", tc.depth)) ||
			!strings.Contains(body, "telecorp_ai_summary_queue_depth_available 1\n") {
			t.Fatalf("expected available depth %d:\n%s", tc.depth, body)
		}
	}
}

func TestMetrics_QueueDepth(t *testing.T) {
	t.Run("jobs waiting in the summary queue", func(t *testing.T) {
		f := newGenFixture()
		uc := usecase.NewChatSummaryUsecaseWithAI(f.summaries, f.chats, f.accounts, f.messages, f.summarizer, nil, 50)
		e := newObsEnv(handler.New(nil, nil, nil, nil, nil, nil, nil, nil, uc, nil))
		for _, chatID := range []int64{101, 102, 103} {
			uc.Enqueue(context.Background(), genCompanyID, chatID)
		}

		if body := metricsBody(t, e); !strings.Contains(body, "telecorp_ai_summary_queue_depth 3\n") {
			t.Fatalf("expected queue depth 3:\n%s", body)
		}
	})

	t.Run("zero without AI", func(t *testing.T) {
		uc := usecase.NewChatSummaryUsecase(nil, nil, nil)
		e := newObsEnv(handler.New(nil, nil, nil, nil, nil, nil, nil, nil, uc, nil))
		uc.Enqueue(context.Background(), 1, 101)

		if body := metricsBody(t, e); !strings.Contains(body, "telecorp_ai_summary_queue_depth 0\n") {
			t.Fatalf("expected queue depth 0:\n%s", body)
		}
	})
}

func TestMetrics_SyncRuns(t *testing.T) {
	e := newObsEnv(newMockHandler())
	metrics := e.handler.Metrics()
	before := time.Now().Add(-time.Second).Unix()
	metrics.ObserveSyncRun(1, 2, nil)
	metrics.ObserveSyncRun(1, 2, nil)
	metrics.ObserveSyncRun(1, 3, errors.New("flood wait"))
	// Нулевой аккаунт: список аккаунтов не получен, учитывается только ошибка.
	metrics.ObserveSyncRun(0, 0, errors.New("list accounts"))
	after := time.Now().Add(time.Second).Unix()

	body := metricsBody(t, e)

	for _, line := range []string{
		`telecorp_telegram_sync_runs_total{result="ok"} 2`,
		`telecorp_telegram_sync_runs_total{result="error"} 2`,
	} {
		if !strings.Contains(body, line+"\n") {
			t.Fatalf("metrics output is missing line %q:\n%s", line, body)
		}
	}
	// Время последнего успеха есть только у успешного аккаунта и оно текущее.
	match := regexp.MustCompile(`(?m)^telecorp_telegram_sync_last_success_timestamp_seconds\{company_id="1",account_id="2"\} (\d+)$`).FindStringSubmatch(body)
	if match == nil {
		t.Fatalf("expected last success timestamp for company 1 account 2:\n%s", body)
	}
	stamp, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil {
		t.Fatalf("timestamp %q is not an integer: %v", match[1], err)
	}
	if stamp < before || stamp > after {
		t.Fatalf("timestamp %d is outside [%d, %d]", stamp, before, after)
	}
	if strings.Contains(body, `account_id="3"`) || strings.Contains(body, `account_id="0"`) {
		t.Fatalf("failed runs must not update the last success timestamp:\n%s", body)
	}
}

func TestMetrics_LabelEscaping(t *testing.T) {
	e := newObsEnv(newMockHandler())
	metrics := e.handler.Metrics()
	metrics.ObserveRequest("GET", "a\nb", 200, 0) // настоящий перевод строки
	metrics.ObserveRequest("GET", `a\nb`, 200, 0) // буквальные обратная косая черта и буква n
	metrics.ObserveRequest(`GE"T`, "/x\\y\nz", 200, 0)

	body := metricsBody(t, e)

	// Разные значения остаются разными сериями, а спецсимволы не разбивают строку серии.
	for _, line := range []string{
		`telecorp_http_requests_total{method="GET",route="a\nb",status="200"} 1`,
		`telecorp_http_requests_total{method="GET",route="a\\nb",status="200"} 1`,
		`telecorp_http_requests_total{method="GE\"T",route="/x\\y\nz",status="200"} 1`,
	} {
		if !strings.Contains(body, line+"\n") {
			t.Fatalf("metrics output is missing escaped line %q:\n%s", line, body)
		}
	}
}

func TestMetrics_ConcurrentRequests(t *testing.T) {
	const goroutines, perGoroutine = 16, 25
	e := newObsEnv(newMockHandler())
	e.registerTestRoutes()

	var wg sync.WaitGroup
	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perGoroutine {
				e.serve(http.MethodGet, "/test/ok", nil)
			}
		}()
	}
	wg.Wait()

	body := metricsBody(t, e)
	total := goroutines * perGoroutine
	for _, line := range []string{
		fmt.Sprintf(`telecorp_http_requests_total{method="GET",route="/test/ok",status="200"} %d`, total),
		fmt.Sprintf(`telecorp_http_request_duration_seconds_count{method="GET",route="/test/ok"} %d`, total),
	} {
		if !strings.Contains(body, line+"\n") {
			t.Fatalf("metrics output is missing line %q:\n%s", line, body)
		}
	}
}
