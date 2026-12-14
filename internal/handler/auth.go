package handler

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

// SetAuth configures authentication and CORS before routes are initialized.
func (h *Handler) SetAuth(auth *usecase.AuthUsecase, required bool, allowedOrigins []string) {
	h.authUsecase = auth
	h.authRequired = required
	h.corsOrigins = allowedOrigins
}

type registerRequest struct {
	CompanyName      string        `json:"company_name"`
	OwnerName        string        `json:"owner_name"`
	Email            string        `json:"email"`
	Password         string        `json:"password"`
	Timezone         string        `json:"timezone"`
	NoReplyThreshold time.Duration `json:"no_reply_threshold"`
}

func (h *Handler) Register(c *gin.Context) {
	var req registerRequest
	if !bindEmailJSON(c, &req) {
		return
	}
	input := usecase.RegisterInput{
		Company: domain.Company{
			Name: req.CompanyName, Timezone: req.Timezone, NoReplyThreshold: req.NoReplyThreshold,
		},
		OwnerName: req.OwnerName, Email: req.Email, Password: req.Password,
	}
	if h.emailVerification != nil {
		challenge, err := h.emailVerification.StartRegistration(c.Request.Context(), input)
		if err != nil {
			writeEmailVerificationError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, challenge)
		return
	}
	if h.authUsecase == nil {
		handleUsecaseError(c, domain.ErrUnavailable, "")
		return
	}
	result, err := h.authUsecase.Register(c.Request.Context(), input)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, gin.H{"token": result.Token, "user": result.User, "company": result.Company})
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (h *Handler) Login(c *gin.Context) {
	var req loginRequest
	if !bindJSON(c, &req) {
		return
	}
	if h.authUsecase == nil {
		handleUsecaseError(c, domain.ErrUnavailable, "")
		return
	}
	result, err := h.authUsecase.Login(c.Request.Context(), req.Email, req.Password)
	if errors.Is(err, domain.ErrInvalidCredentials) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": domain.ErrInvalidCredentials.Error()})
		return
	}
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"token": result.Token, "user": result.User})
}

func (h *Handler) Me(c *gin.Context) {
	claims, ok := AuthClaimsFromGin(c)
	if !ok {
		unauthorized(c)
		return
	}
	user, company, err := h.authUsecase.Me(c.Request.Context(), claims)
	if errors.Is(err, domain.ErrNotFound) {
		unauthorized(c)
		return
	}
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"user": user, "company": company})
}

type inviteManagerRequest struct {
	Email      string `json:"email"`
	Password   string `json:"password"`
	EmployeeID int64  `json:"employee_id"`
}

func (h *Handler) InviteManager(c *gin.Context) {
	claims, ok := AuthClaimsFromGin(c)
	if !ok {
		unauthorized(c)
		return
	}
	if claims.Role != domain.RoleOwner {
		handleUsecaseError(c, domain.ErrForbidden, "")
		return
	}
	var req inviteManagerRequest
	if !bindEmailJSON(c, &req) {
		return
	}
	if h.emailVerification != nil {
		if err := h.emailVerification.IssueInvitation(c.Request.Context(), claims.CompanyID, req.EmployeeID, req.Email); err != nil {
			writeEmailVerificationError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"sent": true})
		return
	}
	user, err := h.authUsecase.InviteManager(c.Request.Context(), claims.CompanyID, usecase.InviteManagerInput{
		Email: req.Email, Password: req.Password, EmployeeID: req.EmployeeID,
	})
	if err != nil {
		handleUsecaseError(c, err, "employee not found")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"id": user.ID, "email": user.Email, "role": user.Role, "employee_id": user.EmployeeID})
}
