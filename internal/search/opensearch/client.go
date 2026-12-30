// Package opensearch реализует usecase.MessageSearchIndex поверх HTTP API OpenSearch
// (RFC 09) на стандартной библиотеке net/http, без дополнительных зависимостей.
//
// Пароль basic auth, тексты сообщений и поисковых запросов не попадают ни в тексты
// ошибок, ни в String()/логи. Классификация ошибок: отказ транспорта, таймаут, отмена
// ctx, ответы 429 и 5xx, а для поиска и 404 (индекс не создан) → domain.ErrUnavailable;
// прочие не-2xx (включая 3xx: редиректы не выполняются) и невалидный ответ →
// domain.ErrBadGateway.
package opensearch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

const (
	// DefaultIndexPrefix — префикс имени индекса, если Config.IndexPrefix пуст (OPENSEARCH_INDEX).
	DefaultIndexPrefix = "telecorp_messages"
	// MaxDimensions — верхняя граница размерности векторов (RFC 09, EMBEDDING_DIMENSIONS 1..4096).
	MaxDimensions = 4096

	// maxIndexNameBytes — ограничение OpenSearch на длину имени индекса.
	maxIndexNameBytes = 255
	// maxSearchK — верхняя граница k (index.max_result_window по умолчанию и предел k для kNN).
	maxSearchK = 10000
	// maxResponseBytes — предел чтения успешного ответа (поиск без _source и bulk-ответы малы).
	maxResponseBytes = 8 << 20
	// maxDrainBytes — предел дочитывания и разбора тела ответа с ошибкой.
	maxDrainBytes = 64 << 10

	contentTypeJSON   = "application/json"
	contentTypeNDJSON = "application/x-ndjson"
	maskedSecret      = "***"
)

var _ usecase.MessageSearchIndex = (*Client)(nil)

// Config — параметры подключения к OpenSearch (RFC 09, «Конфигурация OpenSearch»).
type Config struct {
	// URL — адрес кластера (http/https), допускается путь-префикс; без учётных данных, query и fragment.
	URL string
	// Username и Password — basic auth; пустой Username отключает аутентификацию.
	Username string
	Password string
	// IndexPrefix — префикс имени индекса; пусто — DefaultIndexPrefix.
	IndexPrefix string
	// EmbeddingModel — модель эмбеддингов; пусто — векторный поиск выключен, индекс "<prefix>-text".
	EmbeddingModel string
	// Dimensions — размерность векторов (1..MaxDimensions); учитывается только при непустой модели.
	Dimensions int
	// Timeout — http.Client.Timeout на каждый запрос.
	Timeout time.Duration
}

// String возвращает описание конфигурации без пароля и без учётных данных в URL.
func (c Config) String() string {
	return fmt.Sprintf("opensearch.Config{URL: %q, Username: %q, Password: %q, IndexPrefix: %q, EmbeddingModel: %q, Dimensions: %d, Timeout: %s}",
		safeURL(c.URL), c.Username, maskSecret(c.Password), c.IndexPrefix, c.EmbeddingModel, c.Dimensions, c.Timeout)
}

// GoString маскирует пароль и для формата %#v.
func (c Config) GoString() string { return c.String() }

// LogValue маскирует пароль в slog, в том числе в JSON-обработчике.
func (c Config) LogValue() slog.Value { return slog.StringValue(c.String()) }

// Client — HTTP-клиент OpenSearch для индекса сообщений.
type Client struct {
	baseURL  string
	username string
	password string
	index    string
	// dimensions — длина векторов; 0 — векторный поиск выключен.
	dimensions int
	httpClient *http.Client
}

// New проверяет конфигурацию и создаёт клиент. Сетевых запросов не выполняет.
// Текст ошибок не содержит пароль и URL.
func New(cfg Config) (*Client, error) {
	baseURL, err := normalizeURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	username := strings.TrimSpace(cfg.Username)
	if strings.Contains(username, ":") {
		return nil, errors.New("opensearch: username must not contain ':'")
	}
	if username == "" && cfg.Password != "" {
		return nil, errors.New("opensearch: password is set without username")
	}
	if cfg.Timeout <= 0 {
		return nil, fmt.Errorf("opensearch: timeout must be positive, got %s", cfg.Timeout)
	}
	prefix := strings.TrimSpace(cfg.IndexPrefix)
	if prefix == "" {
		prefix = DefaultIndexPrefix
	}
	if err := validateIndexPrefix(prefix); err != nil {
		return nil, err
	}

	index := prefix + "-text"
	dimensions := 0
	if model := strings.TrimSpace(cfg.EmbeddingModel); model != "" {
		if cfg.Dimensions < 1 || cfg.Dimensions > MaxDimensions {
			return nil, fmt.Errorf("opensearch: dimensions must be between 1 and %d, got %d", MaxDimensions, cfg.Dimensions)
		}
		slug := modelSlug(model)
		if slug == "" {
			return nil, errors.New("opensearch: embedding model name has no characters usable in an index name")
		}
		// Preserve existing canonical names. A lossy slug alone would mix
		// different models such as "acme/mini" and "acme-mini" in one index.
		// The separator cannot occur in a canonical slug.
		if slug != model {
			digest := sha256.Sum256([]byte(model))
			slug += fmt.Sprintf("_%x", digest[:16])
		}
		dimensions = cfg.Dimensions
		index = prefix + "-" + slug + "-" + strconv.Itoa(dimensions)
	}
	if len(index) > maxIndexNameBytes {
		return nil, fmt.Errorf("opensearch: index name exceeds %d bytes", maxIndexNameBytes)
	}

	return &Client{
		baseURL:    baseURL,
		username:   username,
		password:   cfg.Password,
		index:      index,
		dimensions: dimensions,
		httpClient: &http.Client{
			Timeout: cfg.Timeout,
			// Редиректы не выполняются: 3xx классифицируется как неожиданный статус (502),
			// а запрос с учётными данными и текстами не уходит на другой адрес.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// IndexName — физическое имя индекса: "<prefix>-<slug модели>-<размерность>" или "<prefix>-text".
func (c *Client) IndexName() string { return c.index }

// VectorsEnabled сообщает, включён ли векторный поиск (задана модель эмбеддингов).
func (c *Client) VectorsEnabled() bool { return c.dimensions > 0 }

// String возвращает описание клиента без пароля.
func (c Client) String() string {
	auth := "none"
	if c.username != "" {
		auth = "basic"
	}
	return fmt.Sprintf("opensearch.Client{url: %q, index: %q, vectors: %t, dimensions: %d, auth: %s}",
		c.baseURL, c.index, c.dimensions > 0, c.dimensions, auth)
}

// GoString маскирует пароль и для формата %#v.
func (c Client) GoString() string { return c.String() }

// LogValue маскирует пароль в slog.
func (c Client) LogValue() slog.Value { return slog.StringValue(c.String()) }

// normalizeURL проверяет адрес кластера и возвращает его без хвостового "/".
// Текст ошибок не содержит сам URL.
func normalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("opensearch: URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("opensearch: invalid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("opensearch: URL must use http or https scheme")
	}
	if u.Host == "" {
		return "", errors.New("opensearch: URL must contain a host")
	}
	if u.User != nil {
		return "", errors.New("opensearch: URL must not contain credentials; use username and password settings")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("opensearch: URL must not contain query or fragment")
	}
	return scheme + "://" + u.Host + strings.TrimRight(u.EscapedPath(), "/"), nil
}

// validateIndexPrefix: только [a-z0-9_-], первый символ не "-", "_" или "+".
func validateIndexPrefix(prefix string) error {
	for i := 0; i < len(prefix); i++ {
		ch := prefix[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
			continue
		}
		return errors.New("opensearch: index prefix may contain only lowercase latin letters, digits, '_' and '-'")
	}
	if prefix[0] == '-' || prefix[0] == '_' {
		return errors.New("opensearch: index prefix must not start with '-', '_' or '+'")
	}
	return nil
}

// modelSlug переводит имя модели в фрагмент имени индекса: нижний регистр, все символы
// кроме [a-z0-9-] → "-", повторные "-" схлопываются, "-" по краям обрезаются.
func modelSlug(model string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(model) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// safeURL оставляет от адреса только схему, хост и путь.
func safeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "<invalid URL>"
	}
	return u.Scheme + "://" + u.Host + u.EscapedPath()
}

func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	return maskedSecret
}

// do выполняет запрос к OpenSearch. Ошибка транспорта уже классифицирована.
// Вызывающий закрывает resp.Body.
func (c *Client) do(ctx context.Context, op, method, path, contentType string, body []byte) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, fmt.Errorf("opensearch %s: cannot build request", op)
	}
	req.Header.Set("Accept", contentTypeJSON)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.username != "" {
		req.SetBasicAuth(c.username, c.password)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("opensearch %s: %w", op, transportError(ctx, err))
	}
	return resp, nil
}

// readBody проверяет статус и читает тело успешного ответа с ограничением размера.
func readBody(ctx context.Context, op string, resp *http.Response) ([]byte, error) {
	if err := statusError(resp); err != nil {
		return nil, fmt.Errorf("opensearch %s: %w", op, err)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("opensearch %s: response body read failed: %w", op, transportError(ctx, err))
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("%w: opensearch %s: response exceeds %d bytes", domain.ErrBadGateway, op, maxResponseBytes)
	}
	return body, nil
}

// statusError возвращает nil для 2xx, иначе дочитывает (без сохранения) и классифицирует ответ.
// Тело ответа в текст ошибки не попадает.
func statusError(resp *http.Response) error {
	code := resp.StatusCode
	if code >= 200 && code < 300 {
		return nil
	}
	drain(resp.Body)
	switch {
	case code == http.StatusTooManyRequests, code >= 500 && code <= 599:
		return fmt.Errorf("%w: status %d", domain.ErrUnavailable, code)
	default:
		return fmt.Errorf("%w: unexpected status %d", domain.ErrBadGateway, code)
	}
}

func drain(body io.Reader) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, maxDrainBytes)) // содержимое не используется
}

// transportError переводит ошибку транспорта в domain.ErrUnavailable. Текст исходной
// ошибки не включается: в нём может оказаться URL или иные детали запроса.
func transportError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.Canceled) {
			return fmt.Errorf("%w: request canceled", domain.ErrUnavailable)
		}
		return fmt.Errorf("%w: request timed out", domain.ErrUnavailable)
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return fmt.Errorf("%w: request timed out", domain.ErrUnavailable)
	}
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("%w: request canceled", domain.ErrUnavailable)
	}
	var opErr *net.OpError
	switch {
	case errors.As(err, &opErr) && opErr.Op != "":
		return fmt.Errorf("%w: network error, op %s", domain.ErrUnavailable, opErr.Op)
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return fmt.Errorf("%w: connection closed by server", domain.ErrUnavailable)
	default:
		return fmt.Errorf("%w: network error", domain.ErrUnavailable)
	}
}
