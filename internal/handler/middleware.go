package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
)

const authClaimsKey = "auth_claims"

var errAuthenticationRequired = errors.New("authentication required")

func AuthClaimsFromGin(c *gin.Context) (domain.AuthClaims, bool) {
	value, _ := c.Get(authClaimsKey)
	claims, ok := value.(domain.AuthClaims)
	return claims, ok
}

func (h *Handler) requestAuth(c *gin.Context) (domain.AuthClaims, error) {
	if claims, ok := AuthClaimsFromGin(c); ok {
		_, err := domain.ManagerEmployee(c.Request.Context(), claims.CompanyID)
		return claims, err
	}
	if h.authRequired {
		return domain.AuthClaims{}, errAuthenticationRequired
	}
	companyID, err := parseCompanyID(c)
	return domain.AuthClaims{CompanyID: companyID, Role: domain.RoleOwner}, err
}

func (h *Handler) requestCompany(c *gin.Context) (int64, error) {
	claims, err := h.requestAuth(c)
	return claims.CompanyID, err
}

func (h *Handler) createCompanyID(c *gin.Context, bodyCompanyID json.RawMessage) (int64, error) {
	if _, ok := AuthClaimsFromGin(c); ok || h.authRequired || len(bodyCompanyID) == 0 {
		return h.requestCompany(c)
	}
	var companyID int64
	if err := json.Unmarshal(bodyCompanyID, &companyID); err != nil || companyID <= 0 {
		return 0, fmt.Errorf("%w: company_id must be a positive number", domain.ErrValidation)
	}
	return companyID, nil
}

func (h *Handler) RequireRole(role domain.UserRole) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := AuthClaimsFromGin(c)
		switch {
		case !ok && h.authRequired:
			unauthorized(c)
		case (ok && claims.Role != role) || (!ok && role != domain.RoleOwner):
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": domain.ErrForbidden.Error()})
		default:
			c.Next()
		}
	}
}

func (h *Handler) allowDemo(c *gin.Context) bool {
	if _, authenticated := AuthClaimsFromGin(c); authenticated || h.authRequired {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return false
	}
	return true
}

func cors(origins []string) gin.HandlerFunc {
	allowed := make(map[string]struct{}, len(origins))
	for _, origin := range origins {
		allowed[origin] = struct{}{}
	}
	return func(c *gin.Context) {
		c.Writer.Header().Add("Vary", "Origin")
		origin := c.GetHeader("Origin")
		if _, ok := allowed[origin]; origin != "" && ok {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Access-Control-Expose-Headers", "X-Request-ID")
			if c.Request.Method == http.MethodOptions {
				c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Request-ID")
				c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			}
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

func (h *Handler) authenticate() gin.HandlerFunc {
	return func(c *gin.Context) {
		if publicAuthRoute(c.Request.Method, c.Request.URL.Path) {
			c.Next()
			return
		}
		headers := c.Request.Header.Values("Authorization")
		if len(headers) == 0 && !h.authRequired {
			c.Next()
			return
		}
		if len(headers) != 1 || h.authUsecase == nil {
			unauthorized(c)
			return
		}
		fields := strings.Fields(headers[0])
		if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
			unauthorized(c)
			return
		}
		claims, err := h.authUsecase.Authenticate(c.Request.Context(), fields[1])
		if errors.Is(err, domain.ErrInvalidCredentials) {
			unauthorized(c)
			return
		}
		if err != nil {
			handleUsecaseError(c, err, "")
			return
		}

		c.Set(authClaimsKey, claims)
		c.Request = c.Request.WithContext(domain.WithAuthClaims(c.Request.Context(), claims))
		c.Next()
	}
}

func publicAuthRoute(method, path string) bool {
	if method == http.MethodGet {
		return path == "/health" || path == "/metrics"
	}
	if method != http.MethodPost {
		return false
	}
	switch path {
	case "/auth/register", "/auth/register/confirm", "/auth/register/resend", "/auth/invite/accept", "/auth/login":
		return true
	default:
		return false
	}
}

func unauthorized(c *gin.Context) {
	c.Header("WWW-Authenticate", "Bearer")
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
}
