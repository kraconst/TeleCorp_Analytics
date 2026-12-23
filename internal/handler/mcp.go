package handler

import (
	"context"
	"errors"
	"net/http"
	"reflect"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

// mcpPath — единственный маршрут, который принимает API-токен вместо JWT.
const mcpPath = "/mcp"

// APITokenAuthenticator проверяет секрет API-токена и возвращает текущие права его владельца и ID
// токена. Недействительный токен → domain.ErrInvalidCredentials.
type APITokenAuthenticator interface {
	Authenticate(ctx context.Context, secret string) (domain.AuthClaims, int64, error)
}

var _ APITokenAuthenticator = (*usecase.APITokenUsecase)(nil)

// SetMCP подключает MCP-транспорт до обслуживания InitRoutes. allowedOrigins сравниваются с
// заголовком Origin точно; пустой список отклоняет любой запрос с Origin. Если server или tokens
// равен nil, в том числе typed nil, /mcp отвечает 404.
func (h *Handler) SetMCP(server http.Handler, tokens APITokenAuthenticator, allowedOrigins []string) {
	h.mcpServer, h.mcpTokens, h.mcpOrigins = nil, nil, nil
	if isNilDependency(server) || isNilDependency(tokens) {
		return
	}
	h.mcpServer, h.mcpTokens = server, tokens
	h.mcpOrigins = make(map[string]struct{}, len(allowedOrigins))
	for _, origin := range allowedOrigins {
		if origin != "" {
			h.mcpOrigins[origin] = struct{}{}
		}
	}
}

// ServeMCP handles /mcp: проверяет Origin и API-токен, затем передаёт запрос MCP-серверу.
// JWT здесь не принимается: его нельзя отозвать.
func (h *Handler) ServeMCP(c *gin.Context) {
	if h.mcpServer == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "MCP is disabled"})
		return
	}
	if !h.mcpOriginAllowed(c.Request.Header.Values("Origin")) {
		c.JSON(http.StatusForbidden, gin.H{"error": "origin is not allowed"})
		return
	}
	secret, ok := bearerToken(c.Request.Header)
	if !ok {
		unauthorized(c)
		return
	}
	claims, tokenID, err := h.mcpTokens.Authenticate(c.Request.Context(), secret)
	switch {
	case errors.Is(err, domain.ErrInvalidCredentials):
		unauthorized(c)
		return
	case errors.Is(err, domain.ErrUnavailable):
		handleUsecaseError(c, err, "")
		return
	case err != nil:
		// Любой другой сбой внутренний, даже если обёрнутая ошибка похожа на ошибку клиента.
		_ = c.Error(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	c.Set(authClaimsKey, claims)
	ctx := domain.WithAPITokenID(domain.WithAuthClaims(c.Request.Context(), claims), tokenID)
	c.Request = c.Request.WithContext(ctx)
	h.mcpServer.ServeHTTP(c.Writer, c.Request)
}

// mcpOriginAllowed пропускает запрос без Origin: обычные MCP-клиенты, в отличие от браузеров,
// его не шлют.
func (h *Handler) mcpOriginAllowed(origins []string) bool {
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 {
		return false
	}
	_, ok := h.mcpOrigins[origins[0]]
	return ok
}

// isNilDependency распознаёт и typed nil, который после записи в поле-интерфейс уже не равен nil.
func isNilDependency(v any) bool {
	if v == nil {
		return true
	}
	value := reflect.ValueOf(v)
	switch value.Kind() {
	case reflect.Pointer, reflect.Func, reflect.Map:
		return value.IsNil()
	default:
		return false
	}
}
