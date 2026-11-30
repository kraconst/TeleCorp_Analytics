package handler

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
)

const authClaimsKey = "auth_claims"

func AuthClaimsFromGin(c *gin.Context) (domain.AuthClaims, bool) {
	value, _ := c.Get(authClaimsKey)
	claims, ok := value.(domain.AuthClaims)
	return claims, ok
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
			if c.Request.Method == http.MethodOptions {
				c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type")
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
		headers := c.Request.Header.Values("Authorization")
		if len(headers) == 0 && (!h.authRequired || publicAuthRoute(c.Request.Method, c.Request.URL.Path)) {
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
		claims, err := h.authUsecase.VerifyToken(fields[1])
		if err != nil {
			unauthorized(c)
			return
		}

		c.Set(authClaimsKey, claims)
		c.Request = c.Request.WithContext(domain.WithAuthClaims(c.Request.Context(), claims))
		c.Next()
	}
}

func publicAuthRoute(method, path string) bool {
	return method == http.MethodGet && path == "/health" ||
		method == http.MethodPost && (path == "/auth/register" || path == "/auth/login")
}

func unauthorized(c *gin.Context) {
	c.Header("WWW-Authenticate", "Bearer")
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
}
