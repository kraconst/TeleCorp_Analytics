package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

type ChatDetails struct {
	domain.Chat
	Contact *domain.Contact     `json:"contact,omitempty"`
	Summary *domain.ChatSummary `json:"summary,omitempty"`
}

type ChatUsecase struct {
	chats     ChatRepository
	tags      TagRepository
	contacts  ContactRepository
	summaries ChatSummaryRepository
	accounts  AccountRepository
}

func NewChatUsecase(
	chats ChatRepository,
	contacts ContactRepository,
	summaries ChatSummaryRepository,
	accounts AccountRepository,
) *ChatUsecase {
	tags, _ := chats.(TagRepository)
	if isNilDependency(tags) {
		tags = nil
	}
	return &ChatUsecase{
		chats:     chats,
		tags:      tags,
		contacts:  contacts,
		summaries: summaries,
		accounts:  accounts,
	}
}

func isValidChatStatus(status domain.ChatStatus) bool {
	switch status {
	case domain.ChatStatusNewLead,
		domain.ChatStatusNegotiation,
		domain.ChatStatusWaitingReply,
		domain.ChatStatusInterested,
		domain.ChatStatusUnhappy,
		domain.ChatStatusLost,
		domain.ChatStatusActionRequired:
		return true
	default:
		return false
	}
}

func isValidStatusSource(source domain.StatusSource) bool {
	return source == domain.StatusSourceAuto || source == domain.StatusSourceManual
}

func isValidChatPriority(priority domain.ChatPriority) bool {
	return priority == domain.ChatPriorityLow ||
		priority == domain.ChatPriorityNormal ||
		priority == domain.ChatPriorityHigh
}

func normalizeUTCDayStart(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	day := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	return &day
}

func (u *ChatUsecase) SetManualStatus(ctx context.Context, companyID, chatID int64, status domain.ChatStatus) error {
	if companyID <= 0 {
		return fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if chatID <= 0 {
		return fmt.Errorf("%w: invalid chat_id", domain.ErrValidation)
	}
	if !isValidChatStatus(status) {
		return fmt.Errorf("%w: invalid chat status '%s'", domain.ErrValidation, status)
	}
	if _, err := u.GetByID(ctx, companyID, chatID); err != nil {
		return err
	}

	return u.chats.UpdateStatus(ctx, companyID, chatID, status, domain.StatusSourceManual)
}

func (u *ChatUsecase) UpdateAutoStatus(ctx context.Context, companyID, chatID int64, status domain.ChatStatus) error {
	if companyID <= 0 {
		return fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if chatID <= 0 {
		return fmt.Errorf("%w: invalid chat_id", domain.ErrValidation)
	}
	if !isValidChatStatus(status) {
		return fmt.Errorf("%w: invalid chat status '%s'", domain.ErrValidation, status)
	}
	if _, err := u.GetByID(ctx, companyID, chatID); err != nil {
		return err
	}

	return u.chats.UpdateAutoStatus(ctx, companyID, chatID, status)
}

func (u *ChatUsecase) ListByCompany(ctx context.Context, companyID int64, status *domain.ChatStatus, employeeID *int64) ([]domain.Chat, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if status != nil && !isValidChatStatus(*status) {
		return nil, fmt.Errorf("%w: invalid chat status '%s'", domain.ErrValidation, *status)
	}
	employee, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if employee != nil {
		employeeID = employee
	}
	if employeeID != nil && *employeeID <= 0 {
		return nil, fmt.Errorf("%w: invalid employee_id", domain.ErrValidation)
	}
	if isNilDependency(u.chats) {
		return nil, errors.New("chat repository is not configured")
	}
	return u.chats.ListByCompany(ctx, companyID, status, employeeID)
}

func (u *ChatUsecase) ListByFilter(ctx context.Context, filter domain.ChatFilter) ([]domain.Chat, error) {
	if filter.CompanyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if filter.Status != nil && !isValidChatStatus(*filter.Status) {
		return nil, fmt.Errorf("%w: invalid chat status '%s'", domain.ErrValidation, *filter.Status)
	}
	employee, err := domain.ManagerEmployee(ctx, filter.CompanyID)
	if err != nil {
		return nil, err
	}
	if employee != nil {
		filter.EmployeeID = employee
	}
	if filter.EmployeeID != nil && *filter.EmployeeID <= 0 {
		return nil, fmt.Errorf("%w: invalid employee_id", domain.ErrValidation)
	}
	if filter.AccountID != nil && *filter.AccountID <= 0 {
		return nil, fmt.Errorf("%w: invalid account_id", domain.ErrValidation)
	}
	if filter.Priority != nil && !isValidChatPriority(*filter.Priority) {
		return nil, fmt.Errorf("%w: invalid priority '%s'", domain.ErrValidation, *filter.Priority)
	}
	filter.From = normalizeUTCDayStart(filter.From)
	filter.To = normalizeUTCDayStart(filter.To)
	if filter.From != nil && filter.To != nil && filter.From.After(*filter.To) {
		return nil, fmt.Errorf("%w: from cannot be after to", domain.ErrValidation)
	}

	filter.Query = strings.TrimSpace(filter.Query)
	if utf8.RuneCountInString(filter.Query) > 200 {
		return nil, fmt.Errorf("%w: query must be at most 200 characters", domain.ErrValidation)
	}

	if filter.SortBy == "" {
		filter.SortBy = domain.ChatSortLastMessage
	} else if filter.SortBy != domain.ChatSortLastMessage && filter.SortBy != domain.ChatSortAwaitingReply {
		return nil, fmt.Errorf("%w: invalid sort '%s'", domain.ErrValidation, filter.SortBy)
	}

	if filter.Limit == 0 {
		filter.Limit = 50
	} else if filter.Limit < 0 || filter.Limit > 100 {
		return nil, fmt.Errorf("%w: invalid limit %d", domain.ErrValidation, filter.Limit)
	}

	if filter.Offset < 0 {
		return nil, fmt.Errorf("%w: invalid offset %d", domain.ErrValidation, filter.Offset)
	}
	filter.Tags, err = NormalizeFilterTags(filter.Tags)
	if err != nil {
		return nil, fmt.Errorf("tag filter: %w", err)
	}
	filter.ExcludeTags, err = NormalizeFilterTags(filter.ExcludeTags)
	if err != nil {
		return nil, fmt.Errorf("exclude_tag filter: %w", err)
	}
	if isNilDependency(u.chats) {
		return nil, errors.New("chat repository is not configured")
	}

	chats, err := u.chats.ListByFilter(ctx, filter)
	if err != nil {
		return nil, err
	}
	if chats == nil {
		return make([]domain.Chat, 0), nil
	}
	for i := range chats {
		if chats[i].Tags == nil {
			chats[i].Tags = []domain.Tag{}
		}
	}
	return chats, nil
}

func (u *ChatUsecase) GetByID(ctx context.Context, companyID, id int64) (*domain.Chat, error) {
	return chatForCompany(ctx, u.chats, u.accounts, companyID, id)
}

func (u *ChatUsecase) GetDetails(ctx context.Context, companyID, id int64) (*ChatDetails, error) {
	chat, err := u.GetByID(ctx, companyID, id)
	if err != nil {
		return nil, err
	}

	details := &ChatDetails{
		Chat: *chat,
	}
	if u.tags != nil {
		details.Tags, err = u.tags.ListChatTags(ctx, companyID, id)
		if err != nil {
			return nil, fmt.Errorf("list tags for chat details: %w", err)
		}
	}
	if details.Tags == nil {
		details.Tags = []domain.Tag{}
	}

	if !isNilDependency(u.contacts) && chat.ContactID > 0 {
		contact, err := u.contacts.GetByID(ctx, chat.ContactID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return nil, fmt.Errorf("get contact for chat details: %w", err)
		}
		if err == nil && contact != nil && contact.CompanyID == companyID {
			details.Contact = contact
		}
	}

	if !isNilDependency(u.summaries) {
		summary, err := u.summaries.GetByChatID(ctx, companyID, id)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return nil, fmt.Errorf("get summary for chat details: %w", err)
		}
		if err == nil {
			details.Summary = summary
		}
	}

	if err := recheckManagerChatAccess(ctx, u.chats, u.accounts, companyID, id); err != nil {
		return nil, err
	}
	return details, nil
}

func (u *ChatUsecase) Create(ctx context.Context, chat domain.Chat) (*domain.Chat, error) {
	if chat.AccountID <= 0 {
		return nil, fmt.Errorf("%w: invalid account_id", domain.ErrValidation)
	}
	if chat.ContactID <= 0 {
		return nil, fmt.Errorf("%w: invalid contact_id", domain.ErrValidation)
	}

	if chat.Status == "" {
		chat.Status = domain.ChatStatusNewLead
	} else if !isValidChatStatus(chat.Status) {
		return nil, fmt.Errorf("%w: invalid chat status '%s'", domain.ErrValidation, chat.Status)
	}

	if chat.StatusSource == "" {
		chat.StatusSource = domain.StatusSourceAuto
	} else if !isValidStatusSource(chat.StatusSource) {
		return nil, fmt.Errorf("%w: invalid status_source '%s'", domain.ErrValidation, chat.StatusSource)
	}

	if chat.Priority == "" {
		chat.Priority = domain.ChatPriorityNormal
	} else if !isValidChatPriority(chat.Priority) {
		return nil, fmt.Errorf("%w: invalid priority '%s'", domain.ErrValidation, chat.Priority)
	}

	if chat.LastMessageAt.IsZero() {
		chat.LastMessageAt = time.Now().UTC()
	}

	if isNilDependency(u.chats) || isNilDependency(u.contacts) {
		return nil, errors.New("chat or contact repository is not configured")
	}
	acc, err := loadAccount(ctx, u.accounts, chat.AccountID)
	if err != nil {
		return nil, err
	}
	if err := requireOwner(ctx, acc.CompanyID); err != nil {
		return nil, err
	}
	contact, err := u.contacts.GetByID(ctx, chat.ContactID)
	if err != nil {
		return nil, err
	}
	if contact == nil {
		return nil, fmt.Errorf("%w: contact not found", domain.ErrNotFound)
	}
	if acc.CompanyID != contact.CompanyID {
		return nil, fmt.Errorf("%w: account and contact belong to different companies", domain.ErrForbidden)
	}

	id, err := u.chats.Create(ctx, chat)
	if err != nil {
		return nil, fmt.Errorf("usecase create chat: %w", err)
	}

	created, err := loadChat(ctx, u.chats, id)
	if err != nil {
		return nil, fmt.Errorf("get created chat: %w", err)
	}
	return created, nil
}
