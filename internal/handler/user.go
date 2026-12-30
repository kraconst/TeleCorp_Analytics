package handler

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
)

type createUserRequest struct {
	CompanyID  json.RawMessage `json:"company_id"`
	Email      string          `json:"email" binding:"required"`
	Password   string          `json:"password" binding:"required"`
	Role       domain.UserRole `json:"role"`
	EmployeeID *int64          `json:"employee_id"`
}

// --- Users ---

func (h *Handler) ListUsers(c *gin.Context) {
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	if h.userUsecase == nil {
		c.JSON(500, gin.H{"error": "user service unavailable"})
		return
	}

	users, err := h.userUsecase.ListByCompany(c.Request.Context(), companyID)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if users == nil {
		users = make([]domain.User, 0)
	}
	c.JSON(200, users)
}

func (h *Handler) GetUserByID(c *gin.Context) {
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

	if h.userUsecase == nil {
		c.JSON(500, gin.H{"error": "user service unavailable"})
		return
	}

	user, err := h.userUsecase.GetByID(c.Request.Context(), companyID, id)
	if err != nil {
		handleUsecaseError(c, err, "user not found")
		return
	}
	c.JSON(200, user)
}

func (h *Handler) CreateUser(c *gin.Context) {
	_, authenticated := AuthClaimsFromGin(c)
	if !authenticated && (h.authUsecase != nil || h.authRequired) {
		unauthorized(c)
		return
	}
	if h.emailVerification != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "use the employee invitation endpoint"})
		return
	}
	var req createUserRequest
	if !bindJSON(c, &req) {
		return
	}

	companyID, err := h.createCompanyID(c, req.CompanyID)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	if h.userUsecase == nil {
		c.JSON(500, gin.H{"error": "user service unavailable"})
		return
	}

	user := domain.User{
		CompanyID:  companyID,
		Email:      req.Email,
		Role:       req.Role,
		EmployeeID: req.EmployeeID,
		CreatedAt:  time.Now().UTC(),
	}

	id, err := h.userUsecase.CreateWithPassword(c.Request.Context(), user, req.Password)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"id": id, "email": strings.ToLower(strings.TrimSpace(user.Email))})
}
