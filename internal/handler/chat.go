package handler

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type updateChatStatusRequest struct {
	Status domain.ChatStatus `json:"status" binding:"required"`
}

// --- Chats ---

func (h *Handler) parseChatFilter(c *gin.Context) (domain.ChatFilter, error) {
	claims, err := h.requestAuth(c)
	if err != nil {
		return domain.ChatFilter{}, err
	}

	filter := domain.ChatFilter{
		CompanyID:   claims.CompanyID,
		Query:       strings.TrimSpace(c.Query("q")),
		SortBy:      domain.ChatSortLastMessage,
		Limit:       50,
		Offset:      0,
		Tags:        c.QueryArray("tag"),
		ExcludeTags: c.QueryArray("exclude_tag"),
	}

	if s := c.Query("status"); s != "" {
		st := domain.ChatStatus(s)
		switch st {
		case domain.ChatStatusNewLead,
			domain.ChatStatusNegotiation,
			domain.ChatStatusWaitingReply,
			domain.ChatStatusInterested,
			domain.ChatStatusUnhappy,
			domain.ChatStatusLost,
			domain.ChatStatusActionRequired:
			filter.Status = &st
		default:
			return domain.ChatFilter{}, fmt.Errorf("%w: invalid status", domain.ErrValidation)
		}
	}

	if empStr := c.Query("employee_id"); claims.Role == domain.RoleManager {
		filter.EmployeeID = claims.EmployeeID
	} else if empStr != "" {
		empID, err := strconv.ParseInt(empStr, 10, 64)
		if err != nil || empID <= 0 {
			return domain.ChatFilter{}, fmt.Errorf("%w: employee_id must be a positive number", domain.ErrValidation)
		}
		filter.EmployeeID = &empID
	}

	if accStr := c.Query("account_id"); accStr != "" {
		accID, err := strconv.ParseInt(accStr, 10, 64)
		if err != nil || accID <= 0 {
			return domain.ChatFilter{}, fmt.Errorf("%w: account_id must be a positive number", domain.ErrValidation)
		}
		filter.AccountID = &accID
	}

	if p := c.Query("priority"); p != "" {
		pr := domain.ChatPriority(p)
		switch pr {
		case domain.ChatPriorityLow, domain.ChatPriorityNormal, domain.ChatPriorityHigh:
			filter.Priority = &pr
		default:
			return domain.ChatFilter{}, fmt.Errorf("%w: invalid priority", domain.ErrValidation)
		}
	}

	if u := c.Query("unanswered"); u != "" {
		switch u {
		case "true":
			filter.UnansweredOnly = true
		case "false":
			filter.UnansweredOnly = false
		default:
			return domain.ChatFilter{}, fmt.Errorf("%w: unanswered must be true or false", domain.ErrValidation)
		}
	}

	if prob := c.Query("problematic"); prob != "" {
		switch prob {
		case "true":
			filter.ProblematicOnly = true
		case "false":
			filter.ProblematicOnly = false
		default:
			return domain.ChatFilter{}, fmt.Errorf("%w: problematic must be true or false", domain.ErrValidation)
		}
	}

	if fromStr := c.Query("from"); fromStr != "" {
		if len(fromStr) != 10 {
			return domain.ChatFilter{}, fmt.Errorf("%w: from must be in format YYYY-MM-DD", domain.ErrValidation)
		}
		from, err := time.Parse("2006-01-02", fromStr)
		if err != nil {
			return domain.ChatFilter{}, fmt.Errorf("%w: from must be in format YYYY-MM-DD", domain.ErrValidation)
		}
		fromUTC := from.UTC()
		filter.From = &fromUTC
	}

	if toStr := c.Query("to"); toStr != "" {
		if len(toStr) != 10 {
			return domain.ChatFilter{}, fmt.Errorf("%w: to must be in format YYYY-MM-DD", domain.ErrValidation)
		}
		to, err := time.Parse("2006-01-02", toStr)
		if err != nil {
			return domain.ChatFilter{}, fmt.Errorf("%w: to must be in format YYYY-MM-DD", domain.ErrValidation)
		}
		toUTC := to.UTC()
		filter.To = &toUTC
	}

	if filter.From != nil && filter.To != nil && filter.From.After(*filter.To) {
		return domain.ChatFilter{}, fmt.Errorf("%w: from date must not be after to date", domain.ErrValidation)
	}

	if utf8.RuneCountInString(filter.Query) > 200 {
		return domain.ChatFilter{}, fmt.Errorf("%w: q must be at most 200 characters", domain.ErrValidation)
	}

	if sortBy := c.Query("sort"); sortBy != "" {
		switch sortBy {
		case domain.ChatSortLastMessage, domain.ChatSortAwaitingReply:
			filter.SortBy = sortBy
		default:
			return domain.ChatFilter{}, fmt.Errorf("%w: invalid sort", domain.ErrValidation)
		}
	}

	if limitStr := c.Query("limit"); limitStr != "" {
		limit, err := strconv.Atoi(limitStr)
		if err != nil || limit < 1 || limit > 100 {
			return domain.ChatFilter{}, fmt.Errorf("%w: limit must be between 1 and 100", domain.ErrValidation)
		}
		filter.Limit = limit
	}

	if offsetStr := c.Query("offset"); offsetStr != "" {
		offset, err := strconv.Atoi(offsetStr)
		if err != nil || offset < 0 {
			return domain.ChatFilter{}, fmt.Errorf("%w: offset must be a non-negative integer", domain.ErrValidation)
		}
		filter.Offset = offset
	}

	return filter, nil
}

func utcDayStart(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

func (h *Handler) ListChats(c *gin.Context) {
	filter, err := h.parseChatFilter(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	if h.chatUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		filter.Tags, err = usecase.NormalizeFilterTags(filter.Tags)
		if err != nil {
			handleUsecaseError(c, err, "")
			return
		}
		if _, err := usecase.NormalizeFilterTags(filter.ExcludeTags); err != nil {
			handleUsecaseError(c, err, "")
			return
		}
		c.JSON(http.StatusOK, h.filterMockChats(filter))
		return
	}

	chats, err := h.chatUsecase.ListByFilter(c.Request.Context(), filter)
	if err != nil {
		handleUsecaseError(c, err, "chats not found")
		return
	}
	if chats == nil {
		chats = make([]domain.Chat, 0)
	}
	c.JSON(http.StatusOK, chats)
}

func (h *Handler) GetChatByID(c *gin.Context) {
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

	if h.chatUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.RLock()
		var found *usecase.ChatDetails
		for _, chat := range mockChats {
			if chat.ID == id && mockAccountForCompany(chat.AccountID, companyID) != nil {
				chat.Tags = []domain.Tag{}
				details := &usecase.ChatDetails{
					Chat: chat,
				}
				for _, contact := range mockContacts {
					if contact.ID == chat.ContactID && contact.CompanyID == companyID {
						contactCopy := contact
						details.Contact = &contactCopy
						break
					}
				}
				found = details
				break
			}
		}
		mockMu.RUnlock()
		if found != nil {
			c.JSON(200, found)
			return
		}
		c.JSON(404, gin.H{"error": "chat not found"})
		return
	}

	details, err := h.chatUsecase.GetDetails(c.Request.Context(), companyID, id)
	if err != nil {
		handleUsecaseError(c, err, "chat not found")
		return
	}
	c.JSON(200, details)
}

func (h *Handler) UpdateChatStatus(c *gin.Context) {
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

	var req updateChatStatusRequest
	if !bindJSON(c, &req) {
		return
	}

	if h.chatUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		switch req.Status {
		case domain.ChatStatusNewLead,
			domain.ChatStatusNegotiation,
			domain.ChatStatusWaitingReply,
			domain.ChatStatusInterested,
			domain.ChatStatusUnhappy,
			domain.ChatStatusLost,
			domain.ChatStatusActionRequired:
		default:
			c.JSON(400, gin.H{"error": "invalid status"})
			return
		}

		mockMu.Lock()
		found := false
		for i := range mockChats {
			if mockChats[i].ID == id {
				mockChats[i].Status = req.Status
				mockChats[i].StatusSource = domain.StatusSourceManual
				found = true
				break
			}
		}
		mockMu.Unlock()
		if !found {
			c.JSON(404, gin.H{"error": "chat not found"})
			return
		}
		c.JSON(200, gin.H{"status": "updated"})
		return
	}

	err = h.chatUsecase.SetManualStatus(c.Request.Context(), companyID, id, req.Status)
	if err != nil {
		handleUsecaseError(c, err, "chat not found")
		return
	}
	c.JSON(200, gin.H{"status": "updated"})
}
