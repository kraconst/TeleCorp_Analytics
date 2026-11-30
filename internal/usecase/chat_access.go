package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/kraconst/GO_server/internal/domain"
)

func requireOwner(ctx context.Context, companyID int64) error {
	employee, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return err
	}
	if employee != nil {
		return domain.ErrForbidden
	}
	return nil
}

func accountForCompany(ctx context.Context, accounts AccountRepository, companyID, accountID int64) (*domain.Account, error) {
	employee, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	account, err := loadAccount(ctx, accounts, accountID)
	if err != nil {
		return nil, err
	}
	if err := checkAccountAssignment(account, companyID, employee); err != nil {
		return nil, err
	}
	return account, nil
}

func loadAccount(ctx context.Context, accounts AccountRepository, accountID int64) (*domain.Account, error) {
	if isNilDependency(accounts) {
		return nil, errors.New("account repository is not configured")
	}
	account, err := accounts.GetByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if account == nil || account.CompanyID <= 0 {
		return nil, fmt.Errorf("%w: account not found", domain.ErrNotFound)
	}
	return account, nil
}

func checkAccountAssignment(account *domain.Account, companyID int64, employee *int64) error {
	if account.CompanyID != companyID {
		return fmt.Errorf("%w: account not found", domain.ErrNotFound)
	}
	if employee != nil && account.EmployeeID != *employee {
		return domain.ErrForbidden
	}
	return nil
}

func loadChat(ctx context.Context, chats ChatRepository, chatID int64) (*domain.Chat, error) {
	if isNilDependency(chats) {
		return nil, errors.New("chat repository is not configured")
	}
	chat, err := chats.GetByID(ctx, chatID)
	if err != nil {
		return nil, err
	}
	if chat == nil {
		return nil, fmt.Errorf("%w: chat not found", domain.ErrNotFound)
	}
	return chat, nil
}

func chatForCompany(ctx context.Context, chats ChatRepository, accounts AccountRepository, companyID, chatID int64) (*domain.Chat, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if chatID <= 0 {
		return nil, fmt.Errorf("%w: invalid chat_id", domain.ErrValidation)
	}
	employee, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if isNilDependency(accounts) {
		return nil, errors.New("account repository is not configured")
	}
	chat, err := loadChat(ctx, chats, chatID)
	if err != nil {
		return nil, err
	}
	acc, err := loadAccount(ctx, accounts, chat.AccountID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, fmt.Errorf("%w: chat not found", domain.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	if err := checkAccountAssignment(acc, companyID, employee); err != nil {
		return nil, err
	}
	return chat, nil
}

// Recheck after work that could outlive a manager's assignment.
func recheckManagerChatAccess(ctx context.Context, chats ChatRepository, accounts AccountRepository, companyID, chatID int64) error {
	claims, ok := domain.AuthClaimsFrom(ctx)
	if !ok || claims.Role != domain.RoleManager {
		return nil
	}
	_, err := chatForCompany(ctx, chats, accounts, companyID, chatID)
	return err
}
