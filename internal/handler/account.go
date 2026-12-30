package handler

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type createAccountRequest struct {
	CompanyID  json.RawMessage `json:"company_id"`
	EmployeeID *int64          `json:"employee_id"`
	Phone      string          `json:"phone" binding:"required"`
	Username   string          `json:"username"`
}

type assignAccountEmployeeRequest struct {
	EmployeeID int64 `json:"employee_id" binding:"required"`
}

// --- Accounts ---

func (h *Handler) List(c *gin.Context) {
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	if h.accountUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.RLock()
		accounts := make([]domain.Account, len(mockAccounts))
		copy(accounts, mockAccounts)
		mockMu.RUnlock()
		c.JSON(200, accounts)
		return
	}

	accounts, err := h.accountUsecase.List(c.Request.Context(), companyID)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if accounts == nil {
		accounts = make([]domain.Account, 0)
	}
	c.JSON(200, accounts)
}

func (h *Handler) GetByID(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(400, gin.H{"error": "id must be a positive number"})
		return
	}
	from, to, err := parseDateRange(c.Query("from"), c.Query("to"))
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	if h.accountUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.RLock()
		var found *domain.Account
		for _, a := range mockAccounts {
			if a.ID == id {
				cp := a
				found = &cp
				break
			}
		}
		mockMu.RUnlock()
		if found != nil {
			c.JSON(200, *found)
			return
		}
		c.JSON(404, gin.H{"error": "account not found"})
		return
	}

	details, err := h.accountUsecase.GetDetails(c.Request.Context(), companyID, id, from, to)
	if err != nil {
		handleUsecaseError(c, err, "account not found")
		return
	}
	if details.Metrics == nil && h.accountDailyStatsUsecase != nil {
		metrics, err := h.accountDailyStatsUsecase.GetAccountMetrics(c.Request.Context(), companyID, id, from, to)
		if err != nil {
			handleUsecaseError(c, err, "account not found")
			return
		}
		details.Metrics = metrics
	}
	c.JSON(200, details)
}

func (h *Handler) Create(c *gin.Context) {
	var req createAccountRequest
	if !bindJSON(c, &req) {
		return
	}

	companyID, err := h.createCompanyID(c, req.CompanyID)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	var employeeID int64
	if req.EmployeeID != nil {
		employeeID = *req.EmployeeID
	} else if _, authenticated := AuthClaimsFromGin(c); !authenticated {
		employeeID = 1
	}
	if employeeID <= 0 {
		handleUsecaseError(c, fmt.Errorf("%w: employee_id must be a positive number", domain.ErrValidation), "")
		return
	}

	if h.accountUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.Lock()
		acc := domain.Account{
			ID:         int64(len(mockAccounts) + 1),
			CompanyID:  companyID,
			EmployeeID: employeeID,
			Phone:      req.Phone,
			Username:   req.Username,
			Status:     domain.StatusConnecting,
			CreatedAt:  time.Now().UTC(),
		}
		mockAccounts = append(mockAccounts, acc)
		mockMu.Unlock()
		c.JSON(201, acc)
		return
	}

	acc, err := h.accountUsecase.Create(c.Request.Context(), usecase.CreateAccountInput{
		CompanyID:  companyID,
		EmployeeID: employeeID,
		Phone:      req.Phone,
		Username:   req.Username,
	})
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.JSON(201, acc)
}

func (h *Handler) AssignEmployee(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(400, gin.H{"error": "id must be a positive number"})
		return
	}
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	var req assignAccountEmployeeRequest
	if !bindJSON(c, &req) {
		return
	}
	if req.EmployeeID <= 0 {
		c.JSON(400, gin.H{"error": "employee_id must be a positive number"})
		return
	}

	if h.accountUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.Lock()
		found := false
		for i := range mockAccounts {
			if mockAccounts[i].ID == id {
				mockAccounts[i].EmployeeID = req.EmployeeID
				found = true
				break
			}
		}
		mockMu.Unlock()
		if !found {
			c.JSON(404, gin.H{"error": "account not found"})
			return
		}
		c.JSON(200, gin.H{"status": "assigned"})
		return
	}

	err = h.accountUsecase.AssignEmployee(c.Request.Context(), companyID, id, req.EmployeeID)
	if err != nil {
		handleUsecaseError(c, err, "account not found")
		return
	}
	c.JSON(200, gin.H{"status": "assigned"})
}
