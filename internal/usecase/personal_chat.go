package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/kraconst/GO_server/internal/domain"
)

var errConfirmedPersonalChat = fmt.Errorf("%w: confirmed personal chat", domain.ErrForbidden)

func personalChatRepository(chats ChatRepository) ConfirmedPersonalChatRepository {
	repository, _ := chats.(ConfirmedPersonalChatRepository)
	if isNilDependency(repository) {
		return nil
	}
	return repository
}

func requireWorkingChat(ctx context.Context, chats ChatRepository, companyID, chatID int64) error {
	repository := personalChatRepository(chats)
	if repository == nil {
		return nil
	}
	personal, err := repository.IsConfirmedPersonalChat(ctx, companyID, chatID)
	if err != nil {
		return fmt.Errorf("read confirmed personal chat state: %w", err)
	}
	if personal {
		return errConfirmedPersonalChat
	}
	return nil
}

func requireVisibleChatSummary(ctx context.Context, chats ChatRepository, companyID, chatID int64) error {
	err := requireWorkingChat(ctx, chats, companyID, chatID)
	if errors.Is(err, errConfirmedPersonalChat) {
		return fmt.Errorf("%w: chat summary not found", domain.ErrNotFound)
	}
	return err
}
