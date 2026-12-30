package handler

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type Handler struct {
	accountUsecase           *usecase.AccountUsecase
	employeeUsecase          *usecase.EmployeeUsecase
	messageUsecase           *usecase.MessageUsecase
	contactUsecase           *usecase.ContactUsecase
	chatUsecase              *usecase.ChatUsecase
	accountDailyStatsUsecase *usecase.AccountDailyStatsUsecase
	alertUsecase             *usecase.AlertUsecase
	companyUsecase           *usecase.CompanyUsecase
	summaryUsecase           *usecase.ChatSummaryUsecase
	userUsecase              *usecase.UserUsecase
	authUsecase              *usecase.AuthUsecase
	emailVerification        EmailVerificationService
	authRequired             bool
	corsOrigins              []string
	accountSync              AccountSyncService
	accountConnect           AccountConnectService
	search                   SearchService    // nil — поиск не подключён, маршруты поиска отвечают 503
	assistant                AssistantService // nil — ассистент не подключён, маршрут отвечает 503
	apiTokens                APITokenService  // nil — токены не подключены, маршруты /tokens отвечают 503
	mcpServer                http.Handler     // nil — MCP отключён, /mcp отвечает 404
	mcpTokens                APITokenAuthenticator
	mcpOrigins               map[string]struct{}
	demoAlerts               *demoAlertStore
	health                   HealthChecker // nil — проверка БД для /health не подключена
	logger                   *slog.Logger  // nil — slog.Default() на момент запроса
	metrics                  *Metrics
}

func New(
	accountUsecase *usecase.AccountUsecase,
	employeeUsecase *usecase.EmployeeUsecase,
	messageUsecase *usecase.MessageUsecase,
	contactUsecase *usecase.ContactUsecase,
	chatUsecase *usecase.ChatUsecase,
	accountDailyStatsUsecase *usecase.AccountDailyStatsUsecase,
	alertUsecase *usecase.AlertUsecase,
	companyUsecase *usecase.CompanyUsecase,
	summaryUsecase *usecase.ChatSummaryUsecase,
	userUsecase *usecase.UserUsecase,
) *Handler {
	return &Handler{
		accountUsecase:           accountUsecase,
		employeeUsecase:          employeeUsecase,
		messageUsecase:           messageUsecase,
		contactUsecase:           contactUsecase,
		chatUsecase:              chatUsecase,
		accountDailyStatsUsecase: accountDailyStatsUsecase,
		alertUsecase:             alertUsecase,
		companyUsecase:           companyUsecase,
		summaryUsecase:           summaryUsecase,
		userUsecase:              userUsecase,
		demoAlerts:               newDemoAlertStore(),
		metrics:                  NewMetrics(),
	}
}

const maxRequestBodyBytes int64 = 1 << 20 // 1 MiB

func (h *Handler) InitRoutes() *gin.Engine {
	// gin.New вместо gin.Default(): штатный логгер gin пишет текстом и добавляет query string
	// к пути, а его Recovery отвечает пустым 500. Логирование и восстановление — observability.go.
	r := gin.New()
	// Gin sends trailing-slash redirects before running the authentication middleware.
	r.RedirectTrailingSlash = false
	if err := r.SetTrustedProxies(nil); err != nil {
		// Пустой список не может не разобраться; паника допустима только при построении роутера.
		panic(fmt.Sprintf("handler: disable trusted proxies: %v", err))
	}
	r.Use(h.RequestID(), h.ObserveRequest(), h.RecoverPanics())
	r.Use(cors(h.corsOrigins), h.authenticate())
	r.Use(func(c *gin.Context) {
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxRequestBodyBytes)
		}
		c.Next()
	})
	r.GET("/health", h.Health)
	r.GET("/metrics", h.ServeMetrics)
	r.POST("/auth/register", noStore, h.Register)
	r.POST("/auth/register/confirm", noStore, h.ConfirmRegistrationEmail)
	r.POST("/auth/register/resend", noStore, h.ResendRegistrationEmail)
	r.POST("/auth/invite/accept", noStore, h.AcceptEmailInvitation)
	r.POST("/auth/login", h.Login)
	r.GET("/me", h.Me)
	ownerOnly := h.RequireRole(domain.RoleOwner)

	// Accounts
	r.GET("/accounts", h.List)
	r.GET("/accounts/:id", h.GetByID)
	r.POST("/accounts", ownerOnly, h.Create)
	r.POST("/accounts/:id/assign", ownerOnly, h.AssignEmployee)
	r.POST("/accounts/:id/sync", ownerOnly, h.SyncAccount)
	r.GET("/accounts/:id/first-import", noStore, ownerOnly, h.GetFirstImport)
	r.POST("/accounts/:id/first-import/retry", noStore, ownerOnly, h.RetryFirstImport)
	r.POST("/accounts/:id/connect", noStore, ownerOnly, h.StartAccountConnect)
	r.GET("/accounts/:id/connect/status", noStore, ownerOnly, h.AccountConnectStatus)
	r.POST("/accounts/:id/confirm", noStore, ownerOnly, h.ConfirmAccountConnect)
	r.POST("/accounts/:id/connect/cancel", noStore, ownerOnly, h.CancelAccountConnect)
	r.POST("/accounts/:id/disconnect", ownerOnly, h.DisconnectAccount)

	// Employees
	r.GET("/employees", ownerOnly, h.ListEmployees)
	r.GET("/employees/:id", ownerOnly, h.GetEmployeeByID)
	r.POST("/employees", ownerOnly, h.CreateEmployee)
	r.PUT("/employees/:id", ownerOnly, h.UpdateEmployee)
	r.PATCH("/employees/:id", ownerOnly, h.UpdateEmployee)
	r.POST("/employees/:id/deactivate", ownerOnly, h.DeactivateEmployee)

	// Companies
	r.GET("/companies/:id", h.GetCompanyByID)
	r.POST("/companies", ownerOnly, h.CreateCompany)
	r.PATCH("/companies/:id", ownerOnly, h.UpdateCompany)

	// Users
	r.GET("/users", ownerOnly, h.ListUsers)
	r.GET("/users/:id", ownerOnly, h.GetUserByID)
	r.POST("/users", ownerOnly, h.CreateUser)
	r.POST("/users/invite", noStore, ownerOnly, h.InviteManager)

	// Chats
	r.GET("/chats", h.ListChats)
	r.GET("/chats/:id", h.GetChatByID)
	r.POST("/chats/:id/status", h.UpdateChatStatus)
	r.PUT("/chats/:id/tags/:tag_id", h.AttachChatTag)
	r.DELETE("/chats/:id/tags/:tag_id", h.DetachChatTag)

	// Tags
	r.GET("/tags", h.ListTags)
	r.POST("/tags", ownerOnly, h.CreateTag)
	r.PATCH("/tags/:id", ownerOnly, h.UpdateTag)
	r.DELETE("/tags/:id", ownerOnly, h.DeleteTag)

	// Chat Summaries
	r.GET("/chats/:id/summary", h.GetChatSummary)
	r.POST("/chats/:id/summary", h.UpsertChatSummary)
	r.POST("/chats/:id/summary/generate", h.GenerateChatSummary)

	// Contacts
	r.GET("/contacts", h.ListContacts)
	r.GET("/contacts/:id", h.GetContactByID)

	// Messages
	r.GET("/chats/:id/messages", h.ListMessagesByChat)
	r.GET("/chats/:id/analytics", h.GetChatAnalytics)

	// Search
	r.GET("/search/messages", h.SearchMessages)
	r.POST("/search/reindex", ownerOnly, h.ReindexSearch)

	// Assistant
	r.POST("/assistant/query", noStore, h.QueryAssistant)

	// API tokens
	r.GET("/tokens", noStore, h.ListAPITokens)
	r.POST("/tokens", noStore, h.CreateAPIToken)
	r.DELETE("/tokens/:id", noStore, h.RevokeAPIToken)

	// MCP: метод проверяет сам MCP-сервер
	r.Any(mcpPath, h.ServeMCP)

	// Analytics
	r.GET("/analytics/dashboard", ownerOnly, h.GetDashboard)
	r.GET("/analytics/accounts", ownerOnly, h.GetAccountRatings)
	r.POST("/analytics/metrics/query", ownerOnly, h.PreviewMetric)
	r.POST("/analytics/metrics/history", ownerOnly, h.MetricHistory)
	r.POST("/analytics/metrics/chats", ownerOnly, h.MetricChats)
	r.GET("/analytics/metrics/notifications", ownerOnly, h.ListMetricNotifications)
	r.POST("/analytics/metrics/notifications/read", ownerOnly, h.MarkMetricNotificationsRead)
	r.GET("/analytics/metrics/widgets", ownerOnly, h.ListMetricWidgets)
	r.POST("/analytics/metrics/widgets", ownerOnly, h.CreateMetricWidget)
	r.PATCH("/analytics/metrics/widgets/:id", ownerOnly, h.UpdateMetricWidget)
	r.DELETE("/analytics/metrics/widgets/:id", ownerOnly, h.DeleteMetricWidget)

	// Alerts
	r.GET("/alerts", h.ListAlerts)
	r.POST("/alerts/:id/resolve", h.ResolveAlert)
	r.GET("/alert-rules", ownerOnly, h.ListAlertRules)
	r.POST("/alert-rules", ownerOnly, h.CreateAlertRule)
	r.PATCH("/alert-rules/:id", ownerOnly, h.UpdateAlertRule)
	r.DELETE("/alert-rules/:id", ownerOnly, h.DeleteAlertRule)

	return r
}

func (h *Handler) Health(c *gin.Context) {
	if h.health == nil {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
		return
	}
	if err := h.health(c.Request.Context()); err != nil {
		// Причина попадает в access-log (поле error), как в handleUsecaseError;
		// в ответе — фиксированное тело без DSN и внутренних деталей.
		_ = c.Error(err)
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "degraded", "db": "unavailable"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "db": "ok"})
}

func parseCompanyID(c *gin.Context) (int64, error) {
	val := strings.TrimSpace(c.Query("company_id"))
	if val == "" {
		return 1, nil
	}
	id, err := strconv.ParseInt(val, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%w: invalid company_id query parameter", domain.ErrValidation)
	}
	return id, nil
}

func bindJSON(c *gin.Context, dst any) bool {
	if err := c.ShouldBindJSON(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
			return false
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return false
	}
	return true
}

func handleUsecaseError(c *gin.Context, err error, notFoundMsg string) {
	if errors.Is(err, errAuthenticationRequired) {
		unauthorized(c)
		return
	}
	if errors.Is(err, domain.ErrValidation) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if errors.Is(err, domain.ErrForbidden) {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return
	}
	if errors.Is(err, domain.ErrConflict) {
		_ = c.Error(err)
		c.JSON(http.StatusConflict, gin.H{"error": "resource conflict"})
		return
	}
	if errors.Is(err, domain.ErrNotFound) {
		_ = c.Error(err)
		msg := "resource not found"
		if notFoundMsg != "" {
			msg = notFoundMsg
		}
		c.JSON(http.StatusNotFound, gin.H{"error": msg})
		return
	}
	// 503/502: фиксированное тело без err.Error(), чтобы не раскрывать ответ внешнего провайдера (RFC 02, D5/D7).
	if errors.Is(err, domain.ErrUnavailable) {
		_ = c.Error(err)
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "service unavailable"})
		return
	}
	if errors.Is(err, domain.ErrBadGateway) {
		_ = c.Error(err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "bad gateway"})
		return
	}
	_ = c.Error(err)
	c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
}
