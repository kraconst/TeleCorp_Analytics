package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/kraconst/GO_server/internal/domain"
)

func (s *AccountStorage) LoadTelegramEnrollment(ctx context.Context, companyID, accountID int64) (domain.Account, error) {
	var account domain.Account
	if err := validateTelegramAccountIDs(companyID, accountID); err != nil {
		return account, err
	}
	const query = `SELECT id, company_id, phone, telegram_user_id, status FROM accounts WHERE company_id = $1 AND id = $2`
	if err := s.db.GetContext(ctx, &account, query, companyID, accountID); err != nil {
		return account, mapPgError(fmt.Errorf("load account for Telegram enrollment: %w", err))
	}
	return account, nil
}

// ActivateTelegramSession saves the verified session and enqueues the initial
// import for a newly connected, assigned account in the same statement.
func (s *AccountStorage) ActivateTelegramSession(ctx context.Context, account domain.Account, userID int64, ciphertext []byte) error {
	if err := validateTelegramAccountIDs(account.CompanyID, account.ID); err != nil {
		return err
	}
	if userID <= 0 || len(ciphertext) == 0 || (account.TelegramUserID != 0 && account.TelegramUserID != userID) {
		return fmt.Errorf("%w: invalid Telegram enrollment", domain.ErrValidation)
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return mapPgError(fmt.Errorf("begin Telegram enrollment: %w", err))
	}
	defer tx.Rollback()
	const activate = `UPDATE accounts SET session = $5, telegram_user_id = $6, status = 'active'
		WHERE company_id = $1 AND id = $2 AND phone = $3 AND telegram_user_id = $4 RETURNING id`
	var id int64
	err = tx.GetContext(ctx, &id, activate, account.CompanyID, account.ID, account.Phone,
		account.TelegramUserID, ciphertext, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: account changed during Telegram session verification", domain.ErrConflict)
	}
	if err != nil {
		return mapPgError(fmt.Errorf("activate Telegram session: %w", err))
	}
	// Use a fresh statement snapshot after locking the account. A concurrent
	// reassignment may have committed while the activation was waiting.
	if account.TelegramUserID == 0 {
		const queue = `INSERT INTO account_first_imports (company_id, account_id)
			SELECT a.company_id, a.id FROM accounts a
			JOIN employees e ON e.company_id = a.company_id AND e.id = a.employee_id AND e.is_active
			WHERE a.company_id = $1 AND a.id = $2 AND EXISTS (
				SELECT 1 FROM account_assignments aa
				WHERE aa.account_id = a.id AND aa.employee_id = e.id AND aa.to_time IS NULL
			)
			ON CONFLICT (company_id, account_id) DO NOTHING`
		if _, err := tx.ExecContext(ctx, queue, account.CompanyID, id); err != nil {
			return mapPgError(fmt.Errorf("enqueue first Telegram import: %w", err))
		}
	} else {
		const requeue = `UPDATE account_first_imports SET status = 'queued', error = '', updated_at = NOW()
			WHERE company_id = $1 AND account_id = $2 AND status = 'failed' AND error = 'session_invalid'`
		if _, err := tx.ExecContext(ctx, requeue, account.CompanyID, id); err != nil {
			return mapPgError(fmt.Errorf("resume first Telegram import: %w", err))
		}
	}
	if err := tx.Commit(); err != nil {
		return mapPgError(fmt.Errorf("commit Telegram enrollment: %w", err))
	}
	return nil
}
