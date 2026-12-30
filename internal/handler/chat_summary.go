package handler

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
)

type upsertChatSummaryRequest struct {
	Topic           string           `json:"topic"`
	Agreements      string           `json:"agreements"`
	NextStep        string           `json:"next_step"`
	OpenQuestions   string           `json:"open_questions"`
	Risk            domain.RiskLevel `json:"risk"`
	LastMessageID   int64            `json:"last_message_id"`
	BaseGeneratedAt *time.Time       `json:"base_generated_at"`
}

// --- Chat Summaries ---

func (h *Handler) GetChatSummary(c *gin.Context) {
	chatID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || chatID <= 0 {
		c.JSON(400, gin.H{"error": "id must be a positive number"})
		return
	}
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	if h.summaryUsecase == nil {
		c.JSON(500, gin.H{"error": "summary service unavailable"})
		return
	}

	summary, err := h.summaryUsecase.GetByChatID(c.Request.Context(), companyID, chatID)
	if err != nil {
		handleUsecaseError(c, err, "summary not found")
		return
	}
	c.JSON(200, summary)
}

func (h *Handler) UpsertChatSummary(c *gin.Context) {
	chatID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || chatID <= 0 {
		c.JSON(400, gin.H{"error": "id must be a positive number"})
		return
	}
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	var req upsertChatSummaryRequest
	if !bindJSON(c, &req) {
		return
	}

	if h.summaryUsecase == nil {
		c.JSON(500, gin.H{"error": "summary service unavailable"})
		return
	}

	summary := domain.ChatSummary{
		ChatID:          chatID,
		Topic:           req.Topic,
		Agreements:      req.Agreements,
		NextStep:        req.NextStep,
		OpenQuestions:   req.OpenQuestions,
		Risk:            req.Risk,
		LastMessageID:   req.LastMessageID,
		BaseGeneratedAt: req.BaseGeneratedAt,
		GeneratedAt:     time.Now().UTC(),
	}

	if err := h.summaryUsecase.Upsert(c.Request.Context(), companyID, summary); err != nil {
		handleUsecaseError(c, err, "chat not found")
		return
	}
	c.JSON(200, gin.H{"status": "saved"})
}

// GenerateChatSummary строит AI-саммари чата (RFC 02, п.4.1). Request body игнорируется.
// force: отсутствует → false; ровно одно значение "true"/"false"; иное (в т.ч. пустое) → 400.
func (h *Handler) GenerateChatSummary(c *gin.Context) {
	chatID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || chatID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id must be a positive number"})
		return
	}

	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}

	force := false
	if vals, ok := query["force"]; ok {
		if len(vals) != 1 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "force must be true or false"})
			return
		}
		switch vals[0] {
		case "true":
			force = true
		case "false":
			force = false
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "force must be true or false"})
			return
		}
	}

	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	if h.summaryUsecase == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "summary service unavailable"})
		return
	}

	summary, err := h.summaryUsecase.Generate(c.Request.Context(), companyID, chatID, force)
	if err != nil {
		handleUsecaseError(c, err, "chat not found")
		return
	}
	c.JSON(http.StatusOK, summary)
}
