package handler

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/requestid"
)

// Наблюдаемость HTTP-слоя: request_id, access-log на log/slog, Recovery с JSON-ответом,
// проверка здоровья для GET /health и метрики в текстовом формате Prometheus.
// Только стандартная библиотека: внешние зависимости не добавляются.

// RequestIDHeader — заголовок, по которому request_id приходит в запросе и возвращается в ответе.
const RequestIDHeader = "X-Request-ID"

const (
	// maxRequestIDLen ограничивает принятый идентификатор, чтобы чужой заголовок не раздувал логи.
	maxRequestIDLen = 64
	// requestIDBytes — число случайных байтов в сгенерированном идентификаторе (32 символа hex).
	requestIDBytes = 16
	// unknownRoute — метка маршрута для запросов, не сопоставленных ни с одним маршрутом.
	unknownRoute = "unknown"
	// unknownMethod — метка метода, которого нет в стандартном наборе.
	unknownMethod = "other"
	// metricsContentType — текстовый формат экспозиции Prometheus.
	metricsContentType = "text/plain; version=0.0.4; charset=utf-8"
	// maxLoggedErrorLen ограничивает текст ошибки в логе.
	maxLoggedErrorLen = 2048
	// maxLoggedStackLen ограничивает стек паники в логе.
	maxLoggedStackLen = 64 << 10
)

// --- request_id ---

// RequestIDFrom возвращает request_id запроса из контекста или пустую строку, если его нет.
func RequestIDFrom(ctx context.Context) string {
	return requestid.FromContext(ctx)
}

// RequestID читает входной X-Request-ID или генерирует новый идентификатор
// и кладёт его в заголовок ответа и в контекст запроса.
func (h *Handler) RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(RequestIDHeader)
		if !validRequestID(id) {
			id = newRequestID()
		}
		c.Header(RequestIDHeader, id)
		c.Request = c.Request.WithContext(requestid.WithContext(c.Request.Context(), id))
		c.Next()
	}
}

// validRequestID пропускает 1..64 символа из [A-Za-z0-9._-]. Строгая проверка не даёт
// управлять содержимым логов через чужой заголовок (переносы строки, управляющие символы).
func validRequestID(id string) bool {
	if len(id) == 0 || len(id) > maxRequestIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		switch {
		case ch >= '0' && ch <= '9', ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch == '.', ch == '_', ch == '-':
		default:
			return false
		}
	}
	return true
}

// newRequestID возвращает 32 hex-символа из crypto/rand.
func newRequestID() string {
	buf := make([]byte, requestIDBytes)
	// С Go 1.24 rand.Read не возвращает ошибку: при отказе генератора он завершает процесс.
	rand.Read(buf)
	return hex.EncodeToString(buf)
}

// --- access-log и HTTP-метрики ---

// metricMethod оставляет стандартные методы как есть и заменяет остальные фиксированной меткой:
// иначе клиент смог бы плодить серии метрик и раздувать логи произвольными методами.
func metricMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace:
		return method
	}
	return unknownMethod
}

// ObserveRequest обновляет HTTP-метрики и пишет access-log после обработки запроса.
// Ставится раньше RecoverPanics, чтобы паника обработчика тоже попала в лог и в метрики.
func (h *Handler) ObserveRequest() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		method := metricMethod(c.Request.Method)
		route := c.FullPath()
		if route == "" {
			route = unknownRoute
		}
		duration := time.Since(start)
		status := c.Writer.Status()
		h.metrics.ObserveRequest(method, route, status, duration)
		h.logRequest(c, method, route, status, duration)
	}
}

// logRequest пишет одну JSON-строку о запросе: без query string, тел и заголовков.
func (h *Handler) logRequest(c *gin.Context, method, route string, status int, duration time.Duration) {
	level := slog.LevelInfo
	switch {
	case status >= http.StatusInternalServerError:
		level = slog.LevelError
	case status >= http.StatusBadRequest:
		level = slog.LevelWarn
	case route == "/health" || route == "/metrics":
		// Успешные healthcheck и сбор метрик повторяются каждые несколько секунд и иначе
		// забивают лог. Неуспешные пишутся наравне с остальными.
		level = slog.LevelDebug
	}
	ctx := c.Request.Context()
	logger := h.requestLogger(ctx)
	if !logger.Enabled(ctx, level) {
		return
	}
	attrs := []slog.Attr{
		slog.String("method", method),
		slog.String("route", route),
		// Только URL.Path: RawQuery может содержать поисковые запросы и персональные данные.
		slog.String("path", c.Request.URL.Path),
		slog.Int("status", status),
		slog.Float64("duration_ms", float64(duration.Nanoseconds())/float64(time.Millisecond)),
		slog.String("client_ip", c.ClientIP()),
	}
	// Причины ошибок из handleUsecaseError и Health: раньше их печатал штатный логгер gin.
	if errs := c.Errors.ByType(gin.ErrorTypePrivate); len(errs) > 0 {
		attrs = append(attrs, slog.String("error", truncate(strings.Join(errs.Errors(), "; "), maxLoggedErrorLen)))
	}
	logger.LogAttrs(ctx, level, "http request", attrs...)
}

// requestLogger возвращает логгер запроса: заданный через SetLogger или slog.Default(),
// с привязанным request_id.
func (h *Handler) requestLogger(ctx context.Context) *slog.Logger {
	logger := h.logger
	if logger == nil {
		logger = slog.Default()
	}
	if id := RequestIDFrom(ctx); id != "" {
		logger = logger.With("request_id", id)
	}
	return logger
}

// truncate обрезает текст до limit байтов (не разрывая многобайтовый символ) и добавляет многоточие.
func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// --- Recovery ---

// RecoverPanics превращает панику обработчика в JSON 500 и пишет её в лог со стеком.
// Значение паники клиенту не отдаётся. Разрыв соединения и отказ обработчика от ответа
// (http.ErrAbortHandler) не считаются ошибкой сервера: пишется предупреждение без стека.
func (h *Handler) RecoverPanics() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			ctx := c.Request.Context()
			method := metricMethod(c.Request.Method)
			// Как в штатном Recovery gin: разрыв соединения и добровольный отказ обработчика
			// от ответа — не ошибка сервера. Стек тут бесполезен, а ответ уже не написать.
			if err, ok := rec.(error); ok && isConnectionAbort(err) {
				_ = c.Error(err)
				h.requestLogger(ctx).WarnContext(ctx, "http handler aborted",
					"method", method,
					"path", c.Request.URL.Path,
					"error", err,
				)
				c.Abort()
				return
			}
			h.requestLogger(ctx).ErrorContext(ctx, "http handler panic",
				"method", method,
				"path", c.Request.URL.Path,
				"error", truncate(fmt.Sprint(rec), maxLoggedErrorLen),
				"stack", truncate(string(debug.Stack()), maxLoggedStackLen),
			)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		}()
		c.Next()
	}
}

// isConnectionAbort сообщает, что паника вызвана разрывом соединения
// или отказом обработчика от ответа (http.ErrAbortHandler).
func isConnectionAbort(err error) bool {
	return errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, http.ErrAbortHandler)
}

// --- проверка здоровья ---

// HealthChecker проверяет внешнюю зависимость для GET /health.
type HealthChecker func(ctx context.Context) error

// SetHealthChecker подключает проверку БД для GET /health.
// Без проверяющего (unit-тесты) /health всегда отвечает 200.
func (h *Handler) SetHealthChecker(checker HealthChecker) {
	h.health = checker
}

// SetLogger задаёт логгер запросов; nil — slog.Default() на момент запроса.
func (h *Handler) SetLogger(logger *slog.Logger) {
	h.logger = logger
}

// --- метрики ---

// Metrics возвращает регистр метрик для обновления вне HTTP-запросов, например воркером синхронизации.
func (h *Handler) Metrics() *Metrics {
	return h.metrics
}

// Metrics — сборщик метрик. Запись идёт из горутин HTTP-запросов и из фоновых воркеров,
// поэтому все счётчики атомарны. Метки HTTP-семейств ограничены: маршрут — шаблон
// из c.FullPath() или unknown, метод — стандартный или other; поисковых строк в них нет.
// Идентификаторы компаний и аккаунтов встречаются только в метрике времени последней
// успешной синхронизации.
type Metrics struct {
	httpRequests sync.Map // httpKey → *atomic.Uint64
	httpDuration sync.Map // routeKey → *durationStats
	httpErrors   sync.Map // "4xx" | "5xx" → *atomic.Uint64
	syncRuns     sync.Map // "ok" | "error" → *atomic.Uint64
	syncLastOK   sync.Map // accountKey → *atomic.Int64 (Unix time)
}

type routeKey struct {
	method string
	route  string
}

type httpKey struct {
	routeKey
	status int
}

type accountKey struct {
	companyID int64
	accountID int64
}

// durationStats — сумма и число замеров длительности по методу и маршруту.
type durationStats struct {
	count atomic.Uint64
	nanos atomic.Uint64
}

// NewMetrics создаёт пустой регистр метрик.
func NewMetrics() *Metrics {
	return &Metrics{}
}

// ObserveRequest учитывает один HTTP-запрос.
func (m *Metrics) ObserveRequest(method, route string, status int, duration time.Duration) {
	if m == nil {
		return
	}
	key := routeKey{method: method, route: route}
	counterFor(&m.httpRequests, httpKey{routeKey: key, status: status}).Add(1)
	stats, ok := m.httpDuration.Load(key)
	if !ok {
		stats, _ = m.httpDuration.LoadOrStore(key, &durationStats{})
	}
	durationStat := stats.(*durationStats)
	durationStat.count.Add(1)
	if duration > 0 {
		durationStat.nanos.Add(uint64(duration))
	}
	switch {
	case status >= http.StatusInternalServerError:
		counterFor(&m.httpErrors, "5xx").Add(1)
	case status >= http.StatusBadRequest:
		counterFor(&m.httpErrors, "4xx").Add(1)
	}
}

// ObserveSyncRun учитывает один запуск плановой синхронизации. При успехе обновляет время
// последнего успеха аккаунта; отчёт без аккаунта (нулевой accountID — список аккаунтов
// не получен) счётчик запусков увеличивает, но время успеха не обновляет.
func (m *Metrics) ObserveSyncRun(companyID, accountID int64, err error) {
	if m == nil {
		return
	}
	if err != nil {
		counterFor(&m.syncRuns, "error").Add(1)
		return
	}
	counterFor(&m.syncRuns, "ok").Add(1)
	if accountID > 0 {
		key := accountKey{companyID: companyID, accountID: accountID}
		v, ok := m.syncLastOK.Load(key)
		if !ok {
			v, _ = m.syncLastOK.LoadOrStore(key, &atomic.Int64{})
		}
		v.(*atomic.Int64).Store(time.Now().Unix())
	}
}

// counterFor возвращает счётчик для ключа, создавая его только при первом обращении.
func counterFor[K comparable](metrics *sync.Map, key K) *atomic.Uint64 {
	if v, ok := metrics.Load(key); ok {
		return v.(*atomic.Uint64)
	}
	v, _ := metrics.LoadOrStore(key, &atomic.Uint64{})
	return v.(*atomic.Uint64)
}

// Render возвращает метрики в текстовом формате Prometheus. Семейства идут в фиксированном порядке,
// серии — по возрастанию меток, поэтому вывод стабилен между вызовами. Глубина очереди саммари
// передаётся параметром. Отрицательное значение означает ошибку измерения.
func (m *Metrics) Render(queueDepth int) []byte {
	if m == nil {
		m = &Metrics{}
	}
	var buf bytes.Buffer

	writeFamily(&buf, "telecorp_http_requests_total", "counter", "HTTP-запросы по методу, шаблону маршрута и статусу ответа.")
	for _, key := range sortedKeys(&m.httpRequests, lessHTTPKey) {
		writeCounter(&buf, "telecorp_http_requests_total", counterFor(&m.httpRequests, key).Load(),
			"method", key.method, "route", key.route, "status", strconv.Itoa(key.status))
	}

	writeFamily(&buf, "telecorp_http_request_duration_seconds", "summary", "Суммарное время и число HTTP-запросов по методу и шаблону маршрута.")
	for _, key := range sortedKeys(&m.httpDuration, lessRouteKey) {
		v, _ := m.httpDuration.Load(key)
		stats := v.(*durationStats)
		writeSample(&buf, "telecorp_http_request_duration_seconds_sum", formatSeconds(stats.nanos.Load()),
			"method", key.method, "route", key.route)
		writeCounter(&buf, "telecorp_http_request_duration_seconds_count", stats.count.Load(),
			"method", key.method, "route", key.route)
	}

	writeFamily(&buf, "telecorp_http_errors_total", "counter", "HTTP-ответы со статусом 4xx и 5xx.")
	for _, class := range []string{"4xx", "5xx"} {
		if v, ok := m.httpErrors.Load(class); ok {
			writeCounter(&buf, "telecorp_http_errors_total", v.(*atomic.Uint64).Load(), "status_class", class)
		}
	}

	available := "0"
	if queueDepth >= 0 {
		available = "1"
		writeFamily(&buf, "telecorp_ai_summary_queue_depth", "gauge", "Задачи генерации саммари, ожидающие обработки.")
		writeCounter(&buf, "telecorp_ai_summary_queue_depth", uint64(queueDepth))
	}
	writeFamily(&buf, "telecorp_ai_summary_queue_depth_available", "gauge", "Доступность измерения глубины очереди саммари.")
	writeSample(&buf, "telecorp_ai_summary_queue_depth_available", available)

	writeFamily(&buf, "telecorp_telegram_sync_runs_total", "counter", "Запуски плановой синхронизации Telegram по аккаунту.")
	for _, result := range []string{"ok", "error"} {
		if v, ok := m.syncRuns.Load(result); ok {
			writeCounter(&buf, "telecorp_telegram_sync_runs_total", v.(*atomic.Uint64).Load(), "result", result)
		}
	}

	writeFamily(&buf, "telecorp_telegram_sync_last_success_timestamp_seconds", "gauge", "Время последнего успешного запуска плановой синхронизации аккаунта (Unix time).")
	for _, key := range sortedKeys(&m.syncLastOK, lessAccountKey) {
		v, _ := m.syncLastOK.Load(key)
		writeCounter(&buf, "telecorp_telegram_sync_last_success_timestamp_seconds", uint64(v.(*atomic.Int64).Load()),
			"company_id", strconv.FormatInt(key.companyID, 10), "account_id", strconv.FormatInt(key.accountID, 10))
	}

	return buf.Bytes()
}

// ServeMetrics отдаёт метрики в текстовом формате Prometheus.
func (h *Handler) ServeMetrics(c *gin.Context) {
	queueDepth := 0
	if h.summaryUsecase != nil {
		queueDepth = h.summaryUsecase.QueueLenContext(c.Request.Context())
	}
	c.Data(http.StatusOK, metricsContentType, h.metrics.Render(queueDepth))
}

// --- вывод текстового формата ---

// sortedKeys возвращает ключи sync.Map в порядке, заданном less.
func sortedKeys[K comparable](metrics *sync.Map, less func(a, b K) bool) []K {
	keys := make([]K, 0)
	metrics.Range(func(key, _ any) bool {
		k, _ := key.(K)
		keys = append(keys, k)
		return true
	})
	sort.Slice(keys, func(i, j int) bool { return less(keys[i], keys[j]) })
	return keys
}

func lessHTTPKey(a, b httpKey) bool {
	if a.method != b.method {
		return a.method < b.method
	}
	if a.route != b.route {
		return a.route < b.route
	}
	return a.status < b.status
}

func lessRouteKey(a, b routeKey) bool {
	if a.method != b.method {
		return a.method < b.method
	}
	return a.route < b.route
}

func lessAccountKey(a, b accountKey) bool {
	if a.companyID != b.companyID {
		return a.companyID < b.companyID
	}
	return a.accountID < b.accountID
}

// writeFamily пишет обязательные для формата строки HELP и TYPE семейства метрик.
func writeFamily(buf *bytes.Buffer, name, kind, help string) {
	fmt.Fprintf(buf, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
}

// writeSample пишет одну серию; labels — пары «имя, значение».
func writeSample(buf *bytes.Buffer, name, value string, labels ...string) {
	buf.WriteString(name)
	for i := 0; i < len(labels); i += 2 {
		if i == 0 {
			buf.WriteByte('{')
		} else {
			buf.WriteByte(',')
		}
		buf.WriteString(labels[i])
		buf.WriteString(`="`)
		buf.WriteString(escapeLabelValue(labels[i+1]))
		buf.WriteByte('"')
	}
	if len(labels) > 0 {
		buf.WriteByte('}')
	}
	buf.WriteByte(' ')
	buf.WriteString(value)
	buf.WriteByte('\n')
}

// writeCounter пишет целочисленное значение (счётчик или датчик).
func writeCounter(buf *bytes.Buffer, name string, value uint64, labels ...string) {
	writeSample(buf, name, strconv.FormatUint(value, 10), labels...)
}

// escapeLabelValue экранирует обратную косую черту, кавычку и перевод строки по правилам формата.
func escapeLabelValue(v string) string {
	var b strings.Builder
	b.Grow(len(v))
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '"':
			b.WriteString(`\"`)
		default:
			b.WriteByte(v[i])
		}
	}
	return b.String()
}

// formatSeconds переводит сумму наносекунд в секунды без лишних нулей.
func formatSeconds(nanos uint64) string {
	return strconv.FormatFloat(float64(nanos)/1e9, 'g', -1, 64)
}
