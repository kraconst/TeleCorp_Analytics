// Package mcp отдаёт каталог read-only инструментов внешним MCP-клиентам по
// Streamable HTTP (RFC 10, этап B).
//
// Аутентификацию API-токена, проверку Origin и лимит тела запроса выполняет
// handler-слой: сюда запрос приходит с domain.AuthClaims и ID токена в контексте.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/requestid"
)

// DefaultToolTimeout — предел времени вызова инструмента по умолчанию.
const DefaultToolTimeout = 30 * time.Second

const (
	serverName    = "telecorp-analytics"
	serverVersion = "1.0.0"
)

// Catalog — каталог инструментов, права в котором определяются контекстом.
// Реализуется readtools.Catalog.
type Catalog interface {
	List(ctx context.Context) []domain.ToolSpec
	Call(ctx context.Context, name string, args json.RawMessage) (domain.ToolResult, error)
}

// Options — необязательные настройки обработчика.
type Options struct {
	// ToolTimeout ограничивает работу инструментов в одном HTTP-запросе;
	// <= 0 — DefaultToolTimeout. Должен быть меньше WriteTimeout сервера, иначе
	// клиент не получит ответ о таймауте.
	ToolTimeout time.Duration
	// Logger — nil означает slog.Default().
	Logger *slog.Logger
}

type handler struct {
	catalog   Catalog
	timeout   time.Duration
	logger    *slog.Logger
	transport http.Handler
}

// NewHandler создаёт обработчик MCP без состояния: каждый POST независим, и
// права вычисляются заново из его контекста. Запрос без AuthClaims или ID
// API-токена получает 401.
func NewHandler(catalog Catalog, opts Options) http.Handler {
	if opts.ToolTimeout <= 0 {
		opts.ToolTimeout = DefaultToolTimeout
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	h := &handler{catalog: catalog, timeout: opts.ToolTimeout, logger: opts.Logger}

	server := sdk.NewServer(&sdk.Implementation{Name: serverName, Version: serverVersion}, &sdk.ServerOptions{
		Capabilities: &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}},
		// Сессий нет, поэтому и Mcp-Session-Id клиенту не выдаётся.
		GetSessionID: func() string { return "" },
	})
	// Инструменты не регистрируются в SDK: их набор зависит от вызывающего, а
	// вызов незарегистрированного SDK отклонил бы ошибкой протокола, хотя
	// недоступный менеджеру инструмент должен вернуть forbidden.
	server.AddReceivingMiddleware(h.serveTools)
	h.transport = sdk.NewStreamableHTTPHandler(
		func(*http.Request) *sdk.Server { return server },
		&sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
	)
	return h
}

type toolScopeKey struct{}

// toolScope хранит контекст инструментов явно: SDK передаёт обработчикам только
// значения контекста запроса, без отмены и срока.
type toolScope struct {
	ctx context.Context
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	claims, ok := domain.AuthClaimsFrom(r.Context())
	_, hasToken := domain.APITokenIDFrom(r.Context())
	if !ok || !hasToken || claims.UserID <= 0 || claims.CompanyID <= 0 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	ctx := domain.WithAccessSource(r.Context(), domain.AccessSourceMCP)
	toolCtx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	// Срок действует только на инструменты: с ним SDK закрыл бы ответ раньше,
	// чем клиент получит сообщение о таймауте.
	ctx = context.WithValue(ctx, toolScopeKey{}, &toolScope{ctx: toolCtx})
	r = r.WithContext(ctx)
	if r.Method == http.MethodPost && !readSingleMessage(w, r) {
		return
	}
	h.transport.ServeHTTP(w, r)
}

// readSingleMessage читает тело и возвращает его в r.Body либо отвечает ошибкой.
// JSON-RPC батч отклоняется при любой версии протокола: SDK выполняет его
// элементы параллельно, без предела их числа, и копит все ответы в памяти.
func readSingleMessage(w http.ResponseWriter, r *http.Request) bool {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		} else {
			writeError(w, http.StatusBadRequest, "failed to read request body")
		}
		return false
	}
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
		writeError(w, http.StatusBadRequest, "JSON-RPC batch requests are not supported: send one message per request")
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return true
}

// serveTools отвечает на tools/list и tools/call из каталога. SDK вызывает
// обработчики в своих горутинах без recover, поэтому паника перехватывается здесь.
func (h *handler) serveTools(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (result sdk.Result, err error) {
		defer func() {
			recovered := recover()
			if recovered == nil {
				return
			}
			h.logPanic(ctx, method, recovered)
			if _, ok := req.(*sdk.CallToolRequest); ok {
				result, err = toolError("tool failed"), nil
				return
			}
			result, err = nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "internal error"}
		}()

		scope, ok := ctx.Value(toolScopeKey{}).(*toolScope)
		if !ok {
			return nil, errors.New("request scope is missing")
		}
		switch req := req.(type) {
		case *sdk.ListToolsRequest:
			return h.listTools(scope), nil
		case *sdk.CallToolRequest:
			return h.callTool(scope, req.Params), nil
		default:
			return next(ctx, method, req)
		}
	}
}

func (h *handler) listTools(scope *toolScope) *sdk.ListToolsResult {
	specs := h.catalog.List(scope.ctx)
	tools := make([]*sdk.Tool, 0, len(specs))
	for _, spec := range specs {
		tools = append(tools, &sdk.Tool{
			Name:        spec.Name,
			Description: spec.Description,
			InputSchema: spec.InputSchema,
			Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
		})
	}
	return &sdk.ListToolsResult{Tools: tools}
}

func (h *handler) callTool(scope *toolScope, params *sdk.CallToolParamsRaw) *sdk.CallToolResult {
	if err := scope.ctx.Err(); err != nil {
		return h.callError(scope.ctx, params.Name, err)
	}
	result, err := h.catalog.Call(scope.ctx, params.Name, params.Arguments)
	if err != nil {
		return h.callError(scope.ctx, params.Name, err)
	}
	return textResult(string(result.Content))
}

// callError переводит ошибку каталога в безопасный для клиента результат.
func (h *handler) callError(ctx context.Context, name string, err error) *sdk.CallToolResult {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		h.requestLogger(ctx).WarnContext(ctx, "MCP tool timed out", "tool", name, "timeout", h.timeout)
		return toolError("tool timed out")
	case ctx.Err() != nil:
		// Клиент отключился, ответ никто не прочитает.
		return toolError("interrupted")
	case errors.Is(err, domain.ErrValidation):
		return toolError(err.Error())
	case errors.Is(err, domain.ErrForbidden):
		return toolError("forbidden: the user has no access to this tool or data")
	case errors.Is(err, domain.ErrNotFound):
		return toolError("not found")
	case errors.Is(err, domain.ErrUnavailable):
		h.requestLogger(ctx).WarnContext(ctx, "MCP tool unavailable", "tool", name, "error", err)
		return toolError("tool is temporarily unavailable")
	default:
		h.requestLogger(ctx).ErrorContext(ctx, "MCP tool failed", "tool", name, "error", err)
		return toolError("tool failed")
	}
}

// logPanic не пишет произвольное значение паники: в нём могут быть аргументы
// или тексты сообщений. Текст ошибок среды выполнения таких данных не содержит.
func (h *handler) logPanic(ctx context.Context, method string, recovered any) {
	attrs := []any{"method", method, "panic_type", fmt.Sprintf("%T", recovered), "stack", string(debug.Stack())}
	if err, ok := recovered.(runtime.Error); ok {
		attrs = append(attrs, "error", err.Error())
	}
	h.requestLogger(ctx).ErrorContext(ctx, "MCP handler panic", attrs...)
}

func (h *handler) requestLogger(ctx context.Context) *slog.Logger {
	claims, _ := domain.AuthClaimsFrom(ctx)
	tokenID, _ := domain.APITokenIDFrom(ctx)
	logger := h.logger.With("company_id", claims.CompanyID, "user_id", claims.UserID, "api_token_id", tokenID)
	if id := requestid.FromContext(ctx); id != "" {
		logger = logger.With("request_id", id)
	}
	return logger
}

func textResult(text string) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}

// toolError возвращает ошибку в том же формате, что и веб-ассистент.
func toolError(text string) *sdk.CallToolResult {
	result := textResult(string(errorJSON(text)))
	result.IsError = true
	return result
}

func writeError(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(errorJSON(text))
}

func errorJSON(text string) []byte {
	content, err := json.Marshal(map[string]string{"error": text})
	if err != nil {
		return []byte(`{"error":"tool failed"}`)
	}
	return content
}
