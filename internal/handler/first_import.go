package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type FirstImportService interface {
	GetFirstImport(ctx context.Context, companyID, accountID int64) (domain.FirstImport, error)
	RetryFirstImport(ctx context.Context, companyID, accountID int64) (domain.FirstImport, error)
}

func (h *Handler) GetFirstImport(c *gin.Context) {
	service, companyID, accountID, ok := h.firstImportRequest(c)
	if !ok {
		return
	}
	result, err := service.GetFirstImport(c.Request.Context(), companyID, accountID)
	if err != nil {
		writeFirstImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h *Handler) RetryFirstImport(c *gin.Context) {
	service, companyID, accountID, ok := h.firstImportRequest(c)
	if !ok {
		return
	}
	result, err := service.RetryFirstImport(c.Request.Context(), companyID, accountID)
	if err != nil {
		writeFirstImportError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, result)
}

func writeFirstImportError(c *gin.Context, err error) {
	if errors.Is(err, usecase.ErrTelegramUnavailable) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Telegram sync is not configured"})
		return
	}
	handleUsecaseError(c, err, "account import not found")
}

func (h *Handler) firstImportRequest(c *gin.Context) (FirstImportService, int64, int64, bool) {
	claims, ok := AuthClaimsFromGin(c)
	if !ok {
		unauthorized(c)
		return nil, 0, 0, false
	}
	if claims.Role != domain.RoleOwner {
		handleUsecaseError(c, domain.ErrForbidden, "")
		return nil, 0, 0, false
	}
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid account id"})
		return nil, 0, 0, false
	}
	service, ok := h.accountSync.(FirstImportService)
	if !ok {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Telegram sync is not configured"})
		return nil, 0, 0, false
	}
	return service, claims.CompanyID, accountID, true
}
