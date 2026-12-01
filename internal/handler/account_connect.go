package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

// AccountConnectService connects and disconnects an account's Telegram session (RFC 05, 2A).
type AccountConnectService interface {
	Start(ctx context.Context, companyID, accountID int64, mode domain.ConnectMode) (domain.ConnectState, error)
	Status(ctx context.Context, companyID, accountID int64) (domain.ConnectState, error)
	Confirm(ctx context.Context, companyID, accountID int64, code, password string) (domain.ConnectState, error)
	Cancel(ctx context.Context, companyID, accountID int64) error
	Disconnect(ctx context.Context, companyID, accountID int64) (usecase.DisconnectResult, error)
}

// SetAccountConnect installs the connect service before InitRoutes is served.
func (h *Handler) SetAccountConnect(service AccountConnectService) {
	h.accountConnect = service
}

// accountConnectWriteBudget covers the connector's 30 s wait for a login step
// (or the 15 s Telegram logout on disconnect) plus attempt cancellation and DB work,
// so a short server WriteTimeout does not cut the response.
const accountConnectWriteBudget = 60 * time.Second

type startAccountConnectRequest struct {
	Mode domain.ConnectMode `json:"mode"`
}

type confirmAccountConnectRequest struct {
	Code     string `json:"code"`
	Password string `json:"password"`
}

// noStore marks connect responses as uncacheable: they carry login artifacts (QR link).
// It runs before ownerOnly so that 403 responses carry the header too.
func noStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Next()
}

// StartAccountConnect handles POST /accounts/:id/connect.
func (h *Handler) StartAccountConnect(c *gin.Context) {
	companyID, accountID, ok := h.accountConnectScope(c)
	if !ok {
		return
	}
	var req startAccountConnectRequest
	if !decodeOptionalJSON(c, &req) {
		return
	}
	mode := req.Mode
	if mode == "" {
		mode = domain.ConnectModeQR
	}
	if !mode.Valid() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "mode must be qr or phone"})
		return
	}
	if !h.requireAccountConnect(c) || !extendConnectWriteDeadline(c) {
		return
	}

	state, err := h.accountConnect.Start(c.Request.Context(), companyID, accountID, mode)
	if err != nil {
		writeAccountConnectError(c, err)
		return
	}
	c.JSON(http.StatusOK, state)
}

// AccountConnectStatus handles GET /accounts/:id/connect/status.
func (h *Handler) AccountConnectStatus(c *gin.Context) {
	companyID, accountID, ok := h.accountConnectScope(c)
	if !ok || !h.requireAccountConnect(c) {
		return
	}

	state, err := h.accountConnect.Status(c.Request.Context(), companyID, accountID)
	if err != nil {
		writeAccountConnectError(c, err)
		return
	}
	c.JSON(http.StatusOK, state)
}

// ConfirmAccountConnect handles POST /accounts/:id/confirm. The body holds the
// login code and 2FA password: it is never logged or echoed back.
func (h *Handler) ConfirmAccountConnect(c *gin.Context) {
	companyID, accountID, ok := h.accountConnectScope(c)
	if !ok {
		return
	}
	var req confirmAccountConnectRequest
	if !decodeOptionalJSON(c, &req) {
		return
	}
	if !h.requireAccountConnect(c) || !extendConnectWriteDeadline(c) {
		return
	}

	state, err := h.accountConnect.Confirm(c.Request.Context(), companyID, accountID, req.Code, req.Password)
	if err != nil {
		writeAccountConnectError(c, err)
		return
	}
	c.JSON(http.StatusOK, state)
}

// CancelAccountConnect handles POST /accounts/:id/connect/cancel.
func (h *Handler) CancelAccountConnect(c *gin.Context) {
	companyID, accountID, ok := h.accountConnectScope(c)
	if !ok || !h.requireAccountConnect(c) || !extendConnectWriteDeadline(c) {
		return
	}

	if err := h.accountConnect.Cancel(c.Request.Context(), companyID, accountID); err != nil {
		writeAccountConnectError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "canceled"})
}

// DisconnectAccount handles POST /accounts/:id/disconnect. A failed Telegram
// logout is a partial success: 200 with telegram_logout "failed".
func (h *Handler) DisconnectAccount(c *gin.Context) {
	companyID, accountID, ok := h.accountConnectScope(c)
	if !ok {
		return
	}
	if h.accountConnect == nil {
		// The composition root always installs the usecase; disconnect never answers 503.
		_ = c.Error(errors.New("account connect service is not installed"))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	if !extendConnectWriteDeadline(c) {
		return
	}

	result, err := h.accountConnect.Disconnect(c.Request.Context(), companyID, accountID)
	if err != nil {
		writeAccountConnectError(c, err)
		return
	}
	if result.TelegramLogout == usecase.TelegramLogoutFailed && result.LogoutError != nil {
		ctx := c.Request.Context()
		h.requestLogger(ctx).WarnContext(ctx, "telegram logout failed on disconnect",
			"company_id", companyID,
			"account_id", accountID,
			"error", truncate(result.LogoutError.Error(), maxLoggedErrorLen),
		)
	}
	c.JSON(http.StatusOK, result)
}

// accountConnectScope parses :id and resolves the request company.
func (h *Handler) accountConnectScope(c *gin.Context) (companyID, accountID int64, ok bool) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid account id"})
		return 0, 0, false
	}
	companyID, err = h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return 0, 0, false
	}
	return companyID, accountID, true
}

func (h *Handler) requireAccountConnect(c *gin.Context) bool {
	if h.accountConnect == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Telegram is not configured"})
		return false
	}
	return true
}

// decodeOptionalJSON decodes an optional JSON object body: an empty body keeps
// dst at its zero value. Decoder errors are replaced by a fixed text so that the
// body (which may contain a login code or password) is never echoed.
func decodeOptionalJSON(c *gin.Context, dst any) bool {
	if c.Request.Body == nil {
		return true
	}
	decoder := json.NewDecoder(c.Request.Body)
	err := decoder.Decode(dst)
	if errors.Is(err, io.EOF) {
		return true
	}
	if err == nil {
		// Exactly one JSON value: trailing data is malformed input.
		if _, err = decoder.Token(); errors.Is(err, io.EOF) {
			return true
		}
		if err == nil {
			err = errors.New("unexpected data after JSON body")
		}
	}
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
		return false
	}
	c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
	return false
}

// extendConnectWriteDeadline lets a synchronous connect call outlive the
// ordinary API write deadline, as SyncAccount does.
func extendConnectWriteDeadline(c *gin.Context) bool {
	err := http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(accountConnectWriteBudget))
	if err != nil && !errors.Is(err, http.ErrNotSupported) {
		_ = c.Error(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return false
	}
	return true
}

// writeAccountConnectError maps 2A errors to the exact RFC 05 texts before the
// generic mapping, which would hide them behind "resource conflict"/"service unavailable".
func writeAccountConnectError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, usecase.ErrTelegramUnavailable):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Telegram is not configured"})
	case errors.Is(err, usecase.ErrConnectAttemptsLimit):
		_ = c.Error(err)
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "too many connect attempts in progress"})
	case errors.Is(err, usecase.ErrAccountAlreadyConnected):
		_ = c.Error(err)
		c.JSON(http.StatusConflict, gin.H{"error": "account already connected; disconnect first"})
	case errors.Is(err, usecase.ErrConnectNoPendingStep):
		_ = c.Error(err)
		c.JSON(http.StatusConflict, gin.H{"error": "no connect step awaits input"})
	case errors.Is(err, usecase.ErrAccountSyncRunning):
		_ = c.Error(err)
		c.JSON(http.StatusConflict, gin.H{"error": "account sync is running"})
	case errors.Is(err, usecase.ErrConnectCodeRequired):
		c.JSON(http.StatusBadRequest, gin.H{"error": "code is required"})
	case errors.Is(err, usecase.ErrConnectPasswordRequired):
		c.JSON(http.StatusBadRequest, gin.H{"error": "password is required"})
	case errors.Is(err, usecase.ErrConnectInvalidCode):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid code"})
	case errors.Is(err, usecase.ErrConnectInvalidPassword):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid password"})
	case errors.Is(err, context.DeadlineExceeded):
		_ = c.Error(err)
		c.JSON(http.StatusGatewayTimeout, gin.H{"error": "Telegram did not respond in time"})
	default:
		handleUsecaseError(c, err, "account not found")
	}
}
