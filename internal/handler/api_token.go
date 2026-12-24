package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

// APITokenService управляет персональными API-токенами для MCP (RFC 10).
// Права, валидация, лимит и срок действия проверяются в usecase.
type APITokenService interface {
	Create(ctx context.Context, claims domain.AuthClaims, name string, expiresInDays *int) (*domain.APIToken, string, error)
	List(ctx context.Context, claims domain.AuthClaims) ([]domain.APIToken, error)
	Revoke(ctx context.Context, claims domain.AuthClaims, tokenID int64) error
}

var _ APITokenService = (*usecase.APITokenUsecase)(nil)

// errAPITokensNotConfigured — сервис токенов не подключён при сборке приложения.
var errAPITokensNotConfigured = fmt.Errorf("%w: API token service is not installed", domain.ErrUnavailable)

type createAPITokenRequest struct {
	Name          string `json:"name"`
	ExpiresInDays *int   `json:"expires_in_days"`
}

// createAPITokenResponse — единственный ответ, в котором есть секрет токена.
type createAPITokenResponse struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

// SetAPITokens подключает сервис API-токенов до обслуживания InitRoutes.
// nil, в том числе typed nil, оставляет маршруты /tokens отвечать 503.
func (h *Handler) SetAPITokens(service APITokenService) {
	if isNilDependency(service) {
		service = nil
	}
	h.apiTokens = service
}

// ListAPITokens handles GET /tokens.
func (h *Handler) ListAPITokens(c *gin.Context) {
	claims, ok := h.apiTokenCaller(c)
	if !ok {
		return
	}
	tokens, err := h.apiTokens.List(c.Request.Context(), claims)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if tokens == nil {
		tokens = []domain.APIToken{}
	}
	c.JSON(http.StatusOK, tokens)
}

// CreateAPIToken handles POST /tokens.
func (h *Handler) CreateAPIToken(c *gin.Context) {
	claims, ok := h.apiTokenCaller(c)
	if !ok {
		return
	}
	// Пустое тело даёт пустое имя, которое отклоняет usecase.
	var req createAPITokenRequest
	if !decodeOptionalJSON(c, &req) {
		return
	}
	token, secret, err := h.apiTokens.Create(c.Request.Context(), claims, req.Name, req.ExpiresInDays)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		// JWT ещё действует, но его пользователь уже удалён.
		unauthorized(c)
		return
	case errors.Is(err, domain.ErrConflict):
		_ = c.Error(err)
		c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf(
			"active API token limit (%d) reached; revoke an existing token first", usecase.MaxActiveAPITokens)})
		return
	case err != nil:
		handleUsecaseError(c, err, "")
		return
	}
	c.JSON(http.StatusCreated, createAPITokenResponse{
		ID: token.ID, Name: token.Name, Token: secret, ExpiresAt: token.ExpiresAt, CreatedAt: token.CreatedAt,
	})
}

// RevokeAPIToken handles DELETE /tokens/:id.
func (h *Handler) RevokeAPIToken(c *gin.Context) {
	claims, ok := h.apiTokenCaller(c)
	if !ok {
		return
	}
	tokenID, ok := tagPathID(c, "id")
	if !ok {
		return
	}
	if err := h.apiTokens.Revoke(c.Request.Context(), claims, tokenID); err != nil {
		handleUsecaseError(c, err, "API token not found")
		return
	}
	c.Status(http.StatusNoContent)
}

// apiTokenCaller требует пользователя из JWT: в dev-режиме без него у токена не было бы владельца.
func (h *Handler) apiTokenCaller(c *gin.Context) (domain.AuthClaims, bool) {
	claims, ok := AuthClaimsFromGin(c)
	if !ok {
		unauthorized(c)
		return domain.AuthClaims{}, false
	}
	if h.apiTokens == nil {
		handleUsecaseError(c, errAPITokensNotConfigured, "")
		return domain.AuthClaims{}, false
	}
	return claims, true
}
