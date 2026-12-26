package usecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

type MessageUsecase struct {
	messages MessageRepository
	chats    ChatRepository
	accounts AccountRepository
	logs     AccessLogRepository
}

func NewMessageUsecase(messages MessageRepository, chats ChatRepository, accounts AccountRepository) *MessageUsecase {
	return &MessageUsecase{
		messages: messages,
		chats:    chats,
		accounts: accounts,
	}
}

// SetAccessLogRepository configures auditing before serving message history.
func (u *MessageUsecase) SetAccessLogRepository(logs AccessLogRepository) {
	u.logs = logs
}

func (u *MessageUsecase) Create(ctx context.Context, msg domain.Message) (int64, error) {
	if msg.ChatID <= 0 {
		return 0, fmt.Errorf("%w: invalid chat_id", domain.ErrValidation)
	}
	if msg.TelegramMessageID <= 0 {
		return 0, fmt.Errorf("%w: invalid telegram_message_id", domain.ErrValidation)
	}
	if msg.Direction != domain.MessageDirectionIn && msg.Direction != domain.MessageDirectionOut {
		return 0, fmt.Errorf("%w: direction must be 'in' or 'out'", domain.ErrValidation)
	}
	if msg.SentAt.IsZero() {
		msg.SentAt = time.Now().UTC()
	}

	if isNilDependency(u.messages) {
		return 0, errors.New("message repository is not configured")
	}
	if claims, ok := domain.AuthClaimsFrom(ctx); ok {
		if _, err := chatForCompany(ctx, u.chats, u.accounts, claims.CompanyID, msg.ChatID); err != nil {
			return 0, err
		}
	} else {
		chat, err := loadChat(ctx, u.chats, msg.ChatID)
		if err != nil {
			return 0, err
		}
		if _, err := loadAccount(ctx, u.accounts, chat.AccountID); err != nil {
			return 0, err
		}
	}

	id, err := u.messages.Create(ctx, msg)
	if err != nil {
		return 0, fmt.Errorf("usecase create message: %w", err)
	}
	return id, nil
}

func (u *MessageUsecase) ListByChat(ctx context.Context, companyID, chatID int64, limit, offset int) ([]domain.Message, error) {
	if err := validateHistoryRequest(companyID, chatID, limit); err != nil {
		return nil, err
	}
	if offset < 0 {
		return nil, fmt.Errorf("%w: offset must be non-negative", domain.ErrValidation)
	}
	return u.readHistory(ctx, companyID, chatID, func() ([]domain.Message, error) {
		return u.messages.ListByChat(ctx, companyID, chatID, limit, offset)
	})
}

// ListRecentByChat returns the latest limit messages in chronological order with
// the same access checks and auditing as ListByChat.
func (u *MessageUsecase) ListRecentByChat(ctx context.Context, companyID, chatID int64, limit int) ([]domain.Message, error) {
	if err := validateHistoryRequest(companyID, chatID, limit); err != nil {
		return nil, err
	}
	return u.readHistory(ctx, companyID, chatID, func() ([]domain.Message, error) {
		recent, ok := u.messages.(RecentMessageRepository)
		if !ok {
			return nil, errors.New("message repository does not support reading recent messages")
		}
		return recent.ListLatestByChat(ctx, companyID, chatID, limit)
	})
}

func validateHistoryRequest(companyID, chatID int64, limit int) error {
	if companyID <= 0 {
		return fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if chatID <= 0 {
		return fmt.Errorf("%w: invalid chat_id", domain.ErrValidation)
	}
	if limit <= 0 || limit > 100 {
		return fmt.Errorf("%w: limit must be between 1 and 100", domain.ErrValidation)
	}
	return nil
}

// readHistory checks access to the chat, runs read, and returns its messages only
// after an authenticated read has been rechecked and recorded in the access log.
func (u *MessageUsecase) readHistory(ctx context.Context, companyID, chatID int64, read func() ([]domain.Message, error)) ([]domain.Message, error) {
	if _, err := chatForCompany(ctx, u.chats, u.accounts, companyID, chatID); err != nil {
		return nil, err
	}
	if isNilDependency(u.messages) {
		return nil, errors.New("message repository is not configured")
	}
	claims, authenticated := domain.AuthClaimsFrom(ctx)
	if authenticated && isNilDependency(u.logs) {
		return nil, errors.New("access log repository is not configured")
	}

	messages, err := read()
	if err != nil {
		return nil, err
	}
	// A personal tag can be confirmed between loading the card and reading
	// its messages. Ordinary chat history remains accessible to its users.
	if source, _ := domain.AccessSourceFrom(ctx); source == domain.AccessSourceAssistant || source == domain.AccessSourceMCP {
		if err := requireWorkingChat(ctx, u.chats, companyID, chatID); err != nil {
			if errors.Is(err, errConfirmedPersonalChat) {
				return nil, domain.ErrNotFound
			}
			return nil, err
		}
	}
	if authenticated {
		if err := recheckManagerChatAccess(ctx, u.chats, u.accounts, companyID, chatID); err != nil {
			return nil, err
		}
		if err := u.logs.RecordMessageRead(ctx, claims.CompanyID, claims.UserID, chatID); err != nil {
			if errors.Is(err, domain.ErrForbidden) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, fmt.Errorf("record message history access: %w", err)
			}
			return nil, fmt.Errorf("record message history access: %v", err)
		}
	}
	if messages == nil {
		return []domain.Message{}, nil
	}
	return messages, nil
}
