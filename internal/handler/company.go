package handler

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
)

type createCompanyRequest struct {
	Name             string `json:"name" binding:"required"`
	Timezone         string `json:"timezone"`
	NoReplyThreshold int64  `json:"no_reply_threshold"`
}

type updateCompanyRequest struct {
	Name              *string `json:"name"`
	Timezone          *string `json:"timezone"`
	NoReplyThreshold  *int64  `json:"no_reply_threshold"`
	MaxTagsPerCompany *int    `json:"max_tags_per_company"`
	MaxTagsPerChat    *int    `json:"max_tags_per_chat"`
}

// --- Companies ---

func (h *Handler) CreateCompany(c *gin.Context) {
	var req createCompanyRequest
	if !bindJSON(c, &req) {
		return
	}

	if req.NoReplyThreshold < 0 {
		c.JSON(400, gin.H{"error": "no_reply_threshold cannot be negative"})
		return
	}

	if h.companyUsecase == nil {
		c.JSON(500, gin.H{"error": "company service unavailable"})
		return
	}

	id, err := h.companyUsecase.Create(c.Request.Context(), domain.Company{
		Name:             req.Name,
		Timezone:         req.Timezone,
		NoReplyThreshold: time.Duration(req.NoReplyThreshold),
	})
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.JSON(201, gin.H{"id": id, "name": req.Name})
}

func (h *Handler) GetCompanyByID(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(400, gin.H{"error": "id must be a positive number"})
		return
	}
	if _, authenticated := AuthClaimsFromGin(c); authenticated || h.authRequired {
		companyID, err := h.requestCompany(c)
		if err != nil {
			handleUsecaseError(c, err, "")
			return
		}
		if id != companyID {
			handleUsecaseError(c, domain.ErrNotFound, "company not found")
			return
		}
	}

	if h.companyUsecase == nil {
		c.JSON(500, gin.H{"error": "company service unavailable"})
		return
	}

	comp, err := h.companyUsecase.GetByID(c.Request.Context(), id)
	if err != nil {
		handleUsecaseError(c, err, "company not found")
		return
	}
	c.JSON(200, comp)
}

func (h *Handler) UpdateCompany(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id must be a positive number"})
		return
	}
	claims, err := h.requestAuth(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if _, authenticated := AuthClaimsFromGin(c); authenticated || h.authRequired {
		if claims.CompanyID != id {
			handleUsecaseError(c, domain.ErrForbidden, "")
			return
		}
	}

	var req updateCompanyRequest
	if !bindJSON(c, &req) {
		return
	}

	if h.companyUsecase == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "company service unavailable"})
		return
	}

	patch := domain.CompanyPatch{
		Name:              req.Name,
		Timezone:          req.Timezone,
		MaxTagsPerCompany: req.MaxTagsPerCompany,
		MaxTagsPerChat:    req.MaxTagsPerChat,
	}
	if req.NoReplyThreshold != nil {
		threshold := time.Duration(*req.NoReplyThreshold)
		patch.NoReplyThreshold = &threshold
	}

	updated, err := h.companyUsecase.Update(c.Request.Context(), id, patch)
	if err != nil {
		handleUsecaseError(c, err, "company not found")
		return
	}
	c.JSON(http.StatusOK, updated)
}
