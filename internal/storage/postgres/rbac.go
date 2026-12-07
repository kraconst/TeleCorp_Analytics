package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

func requireOwnerScope(ctx context.Context, companyID int64) error {
	employeeID, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return err
	}
	if employeeID != nil {
		return domain.ErrForbidden
	}
	return nil
}

// lockChatAccount keeps ownership stable until a protected mutation commits.
// The caller locks or modifies the chat after this check, in account-first order.
func lockChatAccount(ctx context.Context, tx *sqlx.Tx, companyID, chatID int64, managerEmployeeID *int64) error {
	const query = `
		SELECT a.employee_id
		FROM chats c
		JOIN accounts a ON a.id = c.account_id
		WHERE a.company_id = $1 AND c.id = $2
		FOR SHARE OF a
	`
	var assignedEmployeeID int64
	if err := tx.GetContext(ctx, &assignedEmployeeID, query, companyID, chatID); err != nil {
		return mapPgError(fmt.Errorf("lock chat account: %w", err))
	}
	if managerEmployeeID == nil {
		return nil
	}
	if assignedEmployeeID != *managerEmployeeID {
		return domain.ErrForbidden
	}
	active, err := lockEmployeeActivity(ctx, tx, companyID, *managerEmployeeID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.ErrForbidden
	}
	if err != nil {
		return err
	}
	if !active {
		return domain.ErrForbidden
	}
	return nil
}

func withChatAccess(ctx context.Context, db *sqlx.DB, companyID, chatID int64, execute func(*sqlx.Tx) error) error {
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return err
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin chat transaction: %w", err)
	}
	defer tx.Rollback()
	if err := lockChatAccount(ctx, tx, companyID, chatID, manager); err != nil {
		return err
	}
	if err := execute(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return mapPgError(fmt.Errorf("commit chat transaction: %w", err))
	}
	return nil
}
