package handler

import (
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

var mockMu sync.RWMutex

var mockAccounts = []domain.Account{
	{ID: 1, CompanyID: 1, EmployeeID: 1, Phone: "+79991112233", Username: "@sales_anna", EmployeeName: "Анна", Status: domain.StatusActive, CreatedAt: time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)},
	{ID: 2, CompanyID: 1, EmployeeID: 2, Phone: "+79994445566", Username: "@support_oleg", EmployeeName: "Олег", Status: domain.StatusDisconnected, CreatedAt: time.Date(2026, 9, 15, 14, 30, 0, 0, time.UTC)},
}

var mockEmployees = []domain.Employee{
	{ID: 1, CompanyID: 1, Name: "Анна", Position: "Менеджер по продажам", IsActive: true},
	{ID: 2, CompanyID: 1, Name: "Олег", Position: "Служба поддержки", IsActive: true},
}

var mockMessages = []domain.Message{
	{ID: 1, ChatID: 1, TelegramMessageID: 101, Direction: domain.MessageDirectionIn, Text: "Здравствуйте! Подскажите по условиям.", SentAt: time.Date(2026, 9, 1, 10, 5, 0, 0, time.UTC)},
	{ID: 2, ChatID: 1, TelegramMessageID: 102, Direction: domain.MessageDirectionOut, Text: "Добрый день! Сейчас направлю КП.", SentAt: time.Date(2026, 9, 1, 10, 6, 0, 0, time.UTC)},
}

var mockContacts = []domain.Contact{
	{
		ID:             1,
		CompanyID:      1,
		TelegramUserID: 10001,
		Name:           "Иван Петров",
		Username:       "ivan_p",
	},
	{
		ID:             2,
		CompanyID:      1,
		TelegramUserID: 10002,
		Name:           "Мария Смирнова",
		Username:       "maria_s",
	},
}

var mockChats = []domain.Chat{
	{
		ID:                 1,
		AccountID:          1,
		ContactID:          1,
		Status:             domain.ChatStatusNewLead,
		StatusSource:       domain.StatusSourceAuto,
		Priority:           domain.ChatPriorityNormal,
		LastMessageAt:      time.Date(2026, 9, 1, 10, 6, 0, 0, time.UTC),
		AwaitingReplySince: nil,
		UnreadCount:        0,
	},
	{
		ID:                 2,
		AccountID:          2,
		ContactID:          2,
		Status:             domain.ChatStatusNegotiation,
		StatusSource:       domain.StatusSourceManual,
		Priority:           domain.ChatPriorityHigh,
		LastMessageAt:      time.Date(2026, 9, 15, 15, 0, 0, 0, time.UTC),
		AwaitingReplySince: nil,
		UnreadCount:        1,
	},
}

var mockDashboard = domain.DashboardStats{
	MessagesIn:      1420,
	MessagesOut:     1180,
	ActiveChats:     85,
	NewContacts:     34,
	AvgResponseTime: 4 * time.Minute,
	UnansweredChats: 3,
}

var mockAccountRatings = []domain.AccountRating{
	{
		AccountID:       1,
		Username:        "@sales_anna",
		EmployeeName:    "Анна",
		MessagesIn:      850,
		MessagesOut:     720,
		TotalMessages:   1570,
		ActiveChats:     52,
		NewContacts:     21,
		AvgResponseTime: 3 * time.Minute,
	},
	{
		AccountID:       2,
		Username:        "@support_oleg",
		EmployeeName:    "Олег",
		MessagesIn:      570,
		MessagesOut:     460,
		TotalMessages:   1030,
		ActiveChats:     33,
		NewContacts:     13,
		AvgResponseTime: 5 * time.Minute,
	},
}

// mockAccountForCompany reads the demo accounts while the caller holds mockMu.
func mockAccountForCompany(accountID, companyID int64) *domain.Account {
	for i := range mockAccounts {
		account := &mockAccounts[i]
		if account.ID == accountID && account.CompanyID == companyID {
			return account
		}
	}
	return nil
}

func (h *Handler) filterMockChats(filter domain.ChatFilter) []domain.Chat {
	if len(filter.Tags) != 0 {
		return []domain.Chat{}
	}
	lowerQuery := strings.ToLower(filter.Query)

	var activeAlertChats map[int64]bool
	if filter.ProblematicOnly && h.demoAlerts != nil {
		activeAlertChats = h.demoAlerts.activeChatIDs(filter.CompanyID)
	}

	mockMu.RLock()
	res := make([]domain.Chat, 0)
	for _, chat := range mockChats {
		chatAccount := mockAccountForCompany(chat.AccountID, filter.CompanyID)
		if chatAccount == nil {
			continue
		}
		if filter.Status != nil && chat.Status != *filter.Status {
			continue
		}
		if filter.EmployeeID != nil && chatAccount.EmployeeID != *filter.EmployeeID {
			continue
		}
		if filter.AccountID != nil && chat.AccountID != *filter.AccountID {
			continue
		}
		if filter.Priority != nil && chat.Priority != *filter.Priority {
			continue
		}
		if filter.UnansweredOnly && chat.AwaitingReplySince == nil {
			continue
		}
		if filter.From != nil && chat.LastMessageAt.Before(utcDayStart(*filter.From)) {
			continue
		}
		if filter.To != nil && !chat.LastMessageAt.Before(utcDayStart(*filter.To).AddDate(0, 0, 1)) {
			continue
		}
		if filter.ProblematicOnly {
			isProblematic := activeAlertChats[chat.ID] ||
				chat.Status == domain.ChatStatusUnhappy ||
				chat.Status == domain.ChatStatusLost ||
				chat.Status == domain.ChatStatusActionRequired
			if !isProblematic {
				continue
			}
		}
		if lowerQuery != "" {
			matched := false
			for _, contact := range mockContacts {
				if contact.ID == chat.ContactID && contact.CompanyID == filter.CompanyID {
					if strings.Contains(strings.ToLower(contact.Name), lowerQuery) ||
						strings.Contains(strings.ToLower(contact.Username), lowerQuery) {
						matched = true
					}
					break
				}
			}
			if !matched {
				for _, msg := range mockMessages {
					if msg.ChatID == chat.ID && strings.Contains(strings.ToLower(msg.Text), lowerQuery) {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
		}
		var latestMsg *domain.Message
		for i := range mockMessages {
			msg := &mockMessages[i]
			if msg.ChatID != chat.ID {
				continue
			}
			if latestMsg == nil ||
				msg.SentAt.After(latestMsg.SentAt) ||
				(msg.SentAt.Equal(latestMsg.SentAt) && msg.ID > latestMsg.ID) {
				latestMsg = msg
			}
		}
		if latestMsg != nil {
			chat.LastMessageText = latestMsg.Text
		}
		chat.Tags = []domain.Tag{}
		res = append(res, chat)
	}
	mockMu.RUnlock()

	sort.Slice(res, func(i, j int) bool {
		if filter.SortBy == domain.ChatSortAwaitingReply {
			ai := res[i].AwaitingReplySince
			aj := res[j].AwaitingReplySince
			if ai == nil && aj == nil {
				return res[i].ID > res[j].ID
			}
			if ai == nil {
				return false
			}
			if aj == nil {
				return true
			}
			if ai.Equal(*aj) {
				return res[i].ID > res[j].ID
			}
			return ai.Before(*aj)
		}
		if res[i].LastMessageAt.Equal(res[j].LastMessageAt) {
			return res[i].ID > res[j].ID
		}
		return res[i].LastMessageAt.After(res[j].LastMessageAt)
	})

	if filter.Offset >= len(res) {
		return make([]domain.Chat, 0)
	}
	end := filter.Offset + filter.Limit
	if end > len(res) {
		end = len(res)
	}
	return res[filter.Offset:end]
}
