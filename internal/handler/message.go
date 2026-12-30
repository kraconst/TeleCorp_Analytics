package handler

import (
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
)

// --- Messages ---

func (h *Handler) ListMessagesByChat(c *gin.Context) {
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

	limit := 50
	if l := c.Query("limit"); l != "" {
		parsedLimit, err := strconv.Atoi(l)
		if err != nil || parsedLimit <= 0 || parsedLimit > 100 {
			c.JSON(400, gin.H{"error": "limit must be between 1 and 100"})
			return
		}
		limit = parsedLimit
	}

	offset := 0
	if o := c.Query("offset"); o != "" {
		parsedOffset, err := strconv.Atoi(o)
		if err != nil || parsedOffset < 0 {
			c.JSON(400, gin.H{"error": "offset must be a non-negative number"})
			return
		}
		offset = parsedOffset
	}

	if h.messageUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.RLock()
		res := make([]domain.Message, 0)
		for _, m := range mockMessages {
			if m.ChatID == chatID {
				res = append(res, m)
			}
		}
		mockMu.RUnlock()
		c.JSON(200, res)
		return
	}

	messages, err := h.messageUsecase.ListByChat(c.Request.Context(), companyID, chatID, limit, offset)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if messages == nil {
		messages = make([]domain.Message, 0)
	}
	c.JSON(200, messages)
}
