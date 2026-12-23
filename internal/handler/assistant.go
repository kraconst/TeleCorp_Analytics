package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

// AssistantService отвечает на вопросы пользователя о чатах компании (RFC 10).
// Валидация запроса, RBAC, усечение истории и таймаут выполняются в usecase.
type AssistantService interface {
	Query(ctx context.Context, companyID int64, q domain.AssistantQuery) (domain.AssistantAnswer, error)
}

var _ AssistantService = (*usecase.AssistantUsecase)(nil)

// errAssistantNotConfigured — сервис ассистента не подключён при сборке приложения.
var errAssistantNotConfigured = fmt.Errorf("%w: assistant service is not installed", domain.ErrUnavailable)

// statusClientClosedRequest — нестандартный статус nginx «клиент закрыл соединение».
// Клиент его не получает: он нужен, чтобы отмена не попадала в логи и метрики как 5xx.
const statusClientClosedRequest = 499

type assistantQueryRequest struct {
	Question string                 `json:"question"`
	History  []assistantTurnRequest `json:"history"`
}

type assistantTurnRequest struct {
	Role    domain.AssistantRole `json:"role"`
	Content string               `json:"content"`
}

// SetAssistant подключает сервис ассистента до обслуживания InitRoutes.
// nil, в том числе typed nil, оставляет маршрут ассистента отвечать 503.
func (h *Handler) SetAssistant(service AssistantService) {
	if value := reflect.ValueOf(service); value.Kind() == reflect.Pointer && value.IsNil() {
		service = nil
	}
	h.assistant = service
}

// QueryAssistant handles POST /assistant/query.
func (h *Handler) QueryAssistant(c *gin.Context) {
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if h.assistant == nil {
		writeAssistantError(c, errAssistantNotConfigured)
		return
	}
	// Пустое тело даёт пустой вопрос, который отклоняет usecase.
	var req assistantQueryRequest
	if !decodeOptionalJSON(c, &req) {
		return
	}
	query := domain.AssistantQuery{Question: req.Question}
	for _, turn := range req.History {
		query.History = append(query.History, domain.AssistantTurn{Role: turn.Role, Content: turn.Content})
	}

	answer, err := h.assistant.Query(c.Request.Context(), companyID, query)
	if err != nil {
		writeAssistantError(c, err)
		return
	}
	if answer.Chats == nil {
		answer.Chats = []domain.AssistantChatCard{}
	}
	if answer.ToolsUsed == nil {
		answer.ToolsUsed = []string{}
	}
	c.JSON(http.StatusOK, answer)
}

// writeAssistantError отвечает фиксированными текстами на сбои AI. Причина попадает только
// в access-log: она может содержать ответ провайдера.
func writeAssistantError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, context.Canceled) && errors.Is(c.Request.Context().Err(), context.Canceled):
		_ = c.Error(err)
		c.AbortWithStatus(statusClientClosedRequest)
	case errors.Is(err, context.DeadlineExceeded):
		_ = c.Error(err)
		c.JSON(http.StatusGatewayTimeout, gin.H{"error": "AI assistant did not respond in time"})
	case errors.Is(err, domain.ErrUnavailable):
		_ = c.Error(err)
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "AI assistant is not configured"})
	case errors.Is(err, domain.ErrBadGateway):
		_ = c.Error(err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "AI provider request failed"})
	default:
		handleUsecaseError(c, err, "")
	}
}
