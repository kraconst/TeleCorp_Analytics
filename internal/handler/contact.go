package handler

import (
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
)

// --- Contacts ---

func (h *Handler) ListContacts(c *gin.Context) {
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	if h.contactUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.RLock()
		contacts := make([]domain.Contact, len(mockContacts))
		copy(contacts, mockContacts)
		mockMu.RUnlock()
		c.JSON(200, contacts)
		return
	}

	contacts, err := h.contactUsecase.ListByCompany(c.Request.Context(), companyID)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if contacts == nil {
		contacts = make([]domain.Contact, 0)
	}
	c.JSON(200, contacts)
}

func (h *Handler) GetContactByID(c *gin.Context) {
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

	if h.contactUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.RLock()
		var found *domain.Contact
		for _, contact := range mockContacts {
			if contact.ID == id {
				cp := contact
				found = &cp
				break
			}
		}
		mockMu.RUnlock()
		if found != nil {
			c.JSON(200, *found)
			return
		}
		c.JSON(404, gin.H{"error": "contact not found"})
		return
	}

	contact, err := h.contactUsecase.GetByID(c.Request.Context(), companyID, id)
	if err != nil {
		handleUsecaseError(c, err, "contact not found")
		return
	}
	c.JSON(200, contact)
}
