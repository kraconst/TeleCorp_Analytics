package handler

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
)

type createTagRequest struct {
	Name  string          `json:"name"`
	Slug  string          `json:"slug"`
	Color domain.TagColor `json:"color"`
}

type updateTagRequest struct {
	Name  *string          `json:"name"`
	Color *domain.TagColor `json:"color"`
}

func tagPathID(c *gin.Context, param string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(param), 10, 64)
	if err != nil || id <= 0 {
		handleUsecaseError(c, fmt.Errorf("%w: %s must be a positive number", domain.ErrValidation, param), "")
		return 0, false
	}
	return id, true
}

func (h *Handler) tagCompany(c *gin.Context) (int64, bool) {
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return 0, false
	}
	if h.chatUsecase == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "chat service unavailable"})
		return 0, false
	}
	return companyID, true
}

func (h *Handler) ListTags(c *gin.Context) {
	companyID, ok := h.tagCompany(c)
	if !ok {
		return
	}
	tags, err := h.chatUsecase.ListTags(c.Request.Context(), companyID)
	if err != nil {
		handleUsecaseError(c, err, "company not found")
		return
	}
	c.JSON(http.StatusOK, tags)
}

func (h *Handler) CreateTag(c *gin.Context) {
	companyID, ok := h.tagCompany(c)
	if !ok {
		return
	}
	var req createTagRequest
	if !bindJSON(c, &req) {
		return
	}
	tag, err := h.chatUsecase.CreateTag(c.Request.Context(), companyID, req.Name, req.Slug, req.Color)
	if err != nil {
		handleUsecaseError(c, err, "company not found")
		return
	}
	c.JSON(http.StatusCreated, tag)
}

func (h *Handler) UpdateTag(c *gin.Context) {
	tagID, ok := tagPathID(c, "id")
	if !ok {
		return
	}
	companyID, ok := h.tagCompany(c)
	if !ok {
		return
	}
	var req updateTagRequest
	if !bindJSON(c, &req) {
		return
	}
	tag, err := h.chatUsecase.UpdateTag(c.Request.Context(), companyID, tagID, domain.TagPatch{Name: req.Name, Color: req.Color})
	if err != nil {
		handleUsecaseError(c, err, "tag not found")
		return
	}
	c.JSON(http.StatusOK, tag)
}

func (h *Handler) DeleteTag(c *gin.Context) {
	tagID, ok := tagPathID(c, "id")
	if !ok {
		return
	}
	companyID, ok := h.tagCompany(c)
	if !ok {
		return
	}
	if err := h.chatUsecase.DeleteTag(c.Request.Context(), companyID, tagID); err != nil {
		handleUsecaseError(c, err, "tag not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "deleted"})
}

func (h *Handler) AttachChatTag(c *gin.Context) {
	h.changeChatTag(c, true)
}

func (h *Handler) DetachChatTag(c *gin.Context) {
	h.changeChatTag(c, false)
}

func (h *Handler) changeChatTag(c *gin.Context, attach bool) {
	chatID, ok := tagPathID(c, "id")
	if !ok {
		return
	}
	tagID, ok := tagPathID(c, "tag_id")
	if !ok {
		return
	}
	companyID, ok := h.tagCompany(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	change, status := h.chatUsecase.DetachTag, "detached"
	if attach {
		change, status = h.chatUsecase.AttachTag, "attached"
	}
	if err := change(ctx, companyID, chatID, tagID); err != nil {
		handleUsecaseError(c, err, "chat or tag not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": status})
}
