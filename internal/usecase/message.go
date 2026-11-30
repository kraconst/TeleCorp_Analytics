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
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if chatID <= 0 {
		return nil, fmt.Errorf("%w: invalid chat_id", domain.ErrValidation)
	}
	if limit <= 0 || limit > 100 {
		return nil, fmt.Errorf("%w: limit must be between 1 and 100", domain.ErrValidation)
	}
	if offset < 0 {
		return nil, fmt.Errorf("%w: offset must be non-negative", domain.ErrValidation)
	}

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

	messages, err := u.messages.ListByChat(ctx, companyID, chatID, limit, offset)
	if err != nil {
		return nil, err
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
