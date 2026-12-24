package handler

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
)

type createAlertRuleRequest struct {
	Name      string `json:"name"`
	Condition string `json:"condition"`
	IsActive  *bool  `json:"is_active"`
}

type updateAlertRuleRequest struct {
	Name      *string `json:"name"`
	Condition *string `json:"condition"`
	IsActive  *bool   `json:"is_active"`
}

func alertRulePathID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		handleUsecaseError(c, fmt.Errorf("%w: id must be a positive number", domain.ErrValidation), "")
		return 0, false
	}
	return id, true
}

func (h *Handler) alertRuleCompany(c *gin.Context) (int64, bool) {
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return 0, false
	}
	if h.alertUsecase == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "alert service unavailable"})
		return 0, false
	}
	return companyID, true
}

func (h *Handler) ListAlertRules(c *gin.Context) {
	companyID, ok := h.alertRuleCompany(c)
	if !ok {
		return
	}
	rules, err := h.alertUsecase.ListAlertRules(c.Request.Context(), companyID)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.JSON(http.StatusOK, rules)
}

func (h *Handler) CreateAlertRule(c *gin.Context) {
	companyID, ok := h.alertRuleCompany(c)
	if !ok {
		return
	}
	var req createAlertRuleRequest
	if !bindJSON(c, &req) {
		return
	}
	rule, err := h.alertUsecase.CreateAlertRule(c.Request.Context(), domain.AlertRule{
		CompanyID: companyID,
		Name:      req.Name,
		Condition: req.Condition,
		IsActive:  req.IsActive == nil || *req.IsActive,
	})
	if err != nil {
		handleUsecaseError(c, err, "company not found")
		return
	}
	c.JSON(http.StatusCreated, rule)
}

func (h *Handler) UpdateAlertRule(c *gin.Context) {
	id, ok := alertRulePathID(c)
	if !ok {
		return
	}
	companyID, ok := h.alertRuleCompany(c)
	if !ok {
		return
	}
	var req updateAlertRuleRequest
	if !bindJSON(c, &req) {
		return
	}
	rule, err := h.alertUsecase.UpdateAlertRule(c.Request.Context(), companyID, id, domain.AlertRulePatch{
		Name: req.Name, Condition: req.Condition, IsActive: req.IsActive,
	})
	if err != nil {
		handleUsecaseError(c, err, "alert rule not found")
		return
	}
	c.JSON(http.StatusOK, rule)
}

func (h *Handler) DeleteAlertRule(c *gin.Context) {
	id, ok := alertRulePathID(c)
	if !ok {
		return
	}
	companyID, ok := h.alertRuleCompany(c)
	if !ok {
		return
	}
	if err := h.alertUsecase.DeleteAlertRule(c.Request.Context(), companyID, id); err != nil {
		handleUsecaseError(c, err, "alert rule not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "deleted"})
}
