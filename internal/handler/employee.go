package handler

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type createEmployeeRequest struct {
	CompanyID json.RawMessage `json:"company_id"`
	Name      string          `json:"name" binding:"required"`
	Position  string          `json:"position"`
}

type updateEmployeeRequest struct {
	Name     string `json:"name" binding:"required"`
	Position string `json:"position"`
}

// --- Employees ---

func (h *Handler) ListEmployees(c *gin.Context) {
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	if h.employeeUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.RLock()
		employees := make([]domain.Employee, len(mockEmployees))
		copy(employees, mockEmployees)
		mockMu.RUnlock()
		c.JSON(200, employees)
		return
	}

	employees, err := h.employeeUsecase.List(c.Request.Context(), companyID)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if employees == nil {
		employees = make([]domain.Employee, 0)
	}
	c.JSON(200, employees)
}

func (h *Handler) GetEmployeeByID(c *gin.Context) {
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

	if h.employeeUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.RLock()
		var found *domain.Employee
		for _, e := range mockEmployees {
			if e.ID == id {
				cp := e
				found = &cp
				break
			}
		}
		mockMu.RUnlock()
		if found != nil {
			c.JSON(200, *found)
			return
		}
		c.JSON(404, gin.H{"error": "employee not found"})
		return
	}

	emp, err := h.employeeUsecase.GetByID(c.Request.Context(), companyID, id)
	if err != nil {
		handleUsecaseError(c, err, "employee not found")
		return
	}
	c.JSON(200, emp)
}

func (h *Handler) CreateEmployee(c *gin.Context) {
	var req createEmployeeRequest
	if !bindJSON(c, &req) {
		return
	}

	companyID, err := h.createCompanyID(c, req.CompanyID)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	if h.employeeUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.Lock()
		emp := domain.Employee{
			ID:        int64(len(mockEmployees) + 1),
			CompanyID: companyID,
			Name:      req.Name,
			Position:  req.Position,
			IsActive:  true,
		}
		mockEmployees = append(mockEmployees, emp)
		mockMu.Unlock()
		c.JSON(201, emp)
		return
	}

	emp, err := h.employeeUsecase.Create(c.Request.Context(), usecase.CreateEmployeeInput{
		CompanyID: companyID,
		Name:      req.Name,
		Position:  req.Position,
	})
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.JSON(201, emp)
}

func (h *Handler) UpdateEmployee(c *gin.Context) {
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

	var req updateEmployeeRequest
	if !bindJSON(c, &req) {
		return
	}

	if h.employeeUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.Lock()
		found := false
		for i := range mockEmployees {
			if mockEmployees[i].ID == id {
				mockEmployees[i].Name = req.Name
				mockEmployees[i].Position = req.Position
				found = true
				break
			}
		}
		mockMu.Unlock()
		if !found {
			c.JSON(404, gin.H{"error": "employee not found"})
			return
		}
		c.JSON(200, gin.H{"status": "updated"})
		return
	}

	err = h.employeeUsecase.Update(c.Request.Context(), domain.Employee{
		ID:        id,
		CompanyID: companyID,
		Name:      req.Name,
		Position:  req.Position,
	})
	if err != nil {
		handleUsecaseError(c, err, "employee not found")
		return
	}
	c.JSON(200, gin.H{"status": "updated"})
}

type deactivateEmployeeRequest struct {
	Transfers []struct {
		AccountID  int64 `json:"account_id"`
		EmployeeID int64 `json:"employee_id"`
	} `json:"transfers"`
}

func (h *Handler) DeactivateEmployee(c *gin.Context) {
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

	req := &deactivateEmployeeRequest{}
	if !decodeOptionalJSON(c, &req) {
		return
	}
	if req == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	transfers := make([]domain.AccountTransfer, len(req.Transfers))
	for i, transfer := range req.Transfers {
		transfers[i] = domain.AccountTransfer{AccountID: transfer.AccountID, EmployeeID: transfer.EmployeeID}
	}

	if h.employeeUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		err = deactivateDemoEmployee(companyID, id, len(transfers) > 0)
	} else {
		err = h.employeeUsecase.Deactivate(c.Request.Context(), companyID, id, transfers)
	}
	if err != nil {
		handleUsecaseError(c, err, "employee not found")
		return
	}
	c.JSON(200, gin.H{"status": "deactivated"})
}

func deactivateDemoEmployee(companyID, id int64, hasTransfers bool) error {
	mockMu.Lock()
	defer mockMu.Unlock()
	for i := range mockEmployees {
		employee := &mockEmployees[i]
		if employee.CompanyID != companyID || employee.ID != id {
			continue
		}
		if hasTransfers {
			return domain.ErrUnavailable
		}
		for _, account := range mockAccounts {
			if account.CompanyID == companyID && account.EmployeeID == id {
				return domain.ErrUnavailable
			}
		}
		employee.IsActive = false
		return nil
	}
	return domain.ErrNotFound
}
