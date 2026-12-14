package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type EmailVerificationService interface {
	StartRegistration(ctx context.Context, input usecase.RegisterInput) (usecase.EmailVerification, error)
	ResendRegistration(ctx context.Context, token, email string) (usecase.EmailVerification, error)
	ConfirmRegistration(ctx context.Context, token, code string) (usecase.Registration, error)
	IssueInvitation(ctx context.Context, companyID, employeeID int64, email string) error
	AcceptInvitation(ctx context.Context, token, password string) (usecase.AuthSession, error)
}

// SetEmailVerification installs verification before InitRoutes serves requests.
func (h *Handler) SetEmailVerification(service EmailVerificationService) {
	h.emailVerification = service
}

type confirmRegistrationEmailRequest struct {
	VerificationToken string `json:"verification_token"`
	Code              string `json:"code"`
}

func (h *Handler) ConfirmRegistrationEmail(c *gin.Context) {
	var req confirmRegistrationEmailRequest
	if !bindEmailJSON(c, &req) {
		return
	}
	if h.emailVerification == nil {
		writeEmailVerificationError(c, domain.ErrUnavailable)
		return
	}
	result, err := h.emailVerification.ConfirmRegistration(c.Request.Context(), req.VerificationToken, req.Code)
	if err != nil {
		writeEmailVerificationError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"token": result.Token, "user": result.User, "company": result.Company})
}

type resendRegistrationEmailRequest struct {
	VerificationToken string `json:"verification_token"`
	Email             string `json:"email"`
}

func (h *Handler) ResendRegistrationEmail(c *gin.Context) {
	var req resendRegistrationEmailRequest
	if !bindEmailJSON(c, &req) {
		return
	}
	if h.emailVerification == nil {
		writeEmailVerificationError(c, domain.ErrUnavailable)
		return
	}
	challenge, err := h.emailVerification.ResendRegistration(c.Request.Context(), req.VerificationToken, req.Email)
	if err != nil {
		writeEmailVerificationError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, challenge)
}

type acceptEmailInvitationRequest struct {
	Token    string `json:"token"`
	Password string `json:"password"`
}

func (h *Handler) AcceptEmailInvitation(c *gin.Context) {
	var req acceptEmailInvitationRequest
	if !bindEmailJSON(c, &req) {
		return
	}
	if h.emailVerification == nil {
		writeEmailVerificationError(c, domain.ErrUnavailable)
		return
	}
	session, err := h.emailVerification.AcceptInvitation(c.Request.Context(), req.Token, req.Password)
	if err != nil {
		writeEmailVerificationError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"token": session.Token, "user": session.User})
}

// Email payloads may contain credentials, so parser details are kept out of responses and logs.
func bindEmailJSON(c *gin.Context, dst any) bool {
	if err := c.ShouldBindJSON(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
			return false
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return false
	}
	return true
}

func writeEmailVerificationError(c *gin.Context, err error) {
	// The access log records the route and status. Raw errors may include email or credentials.
	var status int
	var message string
	switch {
	case errors.Is(err, domain.ErrEmailChallengeInvalid):
		status, message = http.StatusBadRequest, domain.ErrEmailChallengeInvalid.Error()
	case errors.Is(err, domain.ErrEmailRateLimited):
		status, message = http.StatusTooManyRequests, domain.ErrEmailRateLimited.Error()
	case errors.Is(err, domain.ErrValidation):
		status, message = http.StatusBadRequest, domain.ErrValidation.Error()
	case errors.Is(err, domain.ErrForbidden):
		status, message = http.StatusForbidden, domain.ErrForbidden.Error()
	case errors.Is(err, domain.ErrNotFound):
		status, message = http.StatusNotFound, "resource not found"
	case errors.Is(err, domain.ErrConflict):
		status, message = http.StatusConflict, "resource conflict"
	case errors.Is(err, domain.ErrUnavailable):
		status, message = http.StatusServiceUnavailable, "email verification unavailable"
	default:
		status, message = http.StatusInternalServerError, "internal server error"
	}
	c.JSON(status, gin.H{"error": message})
}
