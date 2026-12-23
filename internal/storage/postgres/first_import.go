package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

const firstImportColumns = `company_id, account_id, status, new_chats, new_messages, error, updated_at`

var firstImportErrorCode = regexp.MustCompile(`^[a-z0-9_]{0,64}$`)

// ClaimFirstImport leases one eligible job without holding a lock during sync.
func (s *TelegramSyncStorage) ClaimFirstImport(ctx context.Context, leaseToken string, leaseDuration time.Duration) (*domain.FirstImport, error) {
	if leaseToken == "" || leaseDuration < time.Microsecond {
		return nil, fmt.Errorf("%w: invalid first import lease", domain.ErrValidation)
	}
	const query = `
		WITH candidate AS (
			SELECT i.company_id, i.account_id
			FROM account_first_imports i
			JOIN accounts a ON a.company_id = i.company_id AND a.id = i.account_id
			WHERE a.status = 'active' AND octet_length(a.session) > 0
			  AND (i.status = 'queued' OR (i.status = 'running' AND i.lease_until <= NOW()))
			ORDER BY i.updated_at, i.company_id, i.account_id
			LIMIT 1
			FOR UPDATE OF i SKIP LOCKED
		)
		UPDATE account_first_imports i
		SET status = 'running', lease_token = $1, lease_until = NOW() + $2::bigint * INTERVAL '1 microsecond',
			error = '', updated_at = NOW()
		FROM candidate
		WHERE i.company_id = candidate.company_id AND i.account_id = candidate.account_id
		RETURNING i.company_id, i.account_id, i.status, i.new_chats, i.new_messages, i.error, i.updated_at
	`
	var job domain.FirstImport
	err := s.db.GetContext(ctx, &job, query, leaseToken, leaseDuration.Microseconds())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, mapPgError(fmt.Errorf("claim first Telegram import: %w", err))
	}
	return &job, nil
}

// FinishFirstImport records the terminal state only while the caller owns the lease.
func (s *TelegramSyncStorage) FinishFirstImport(ctx context.Context, companyID, accountID int64, leaseToken, failure string) error {
	if err := validateTelegramAccountIDs(companyID, accountID); err != nil {
		return err
	}
	if leaseToken == "" || !firstImportErrorCode.MatchString(failure) {
		return fmt.Errorf("%w: invalid first import result", domain.ErrValidation)
	}
	const query = `
		UPDATE account_first_imports
		SET status = CASE WHEN $4 = '' THEN 'succeeded' ELSE 'failed' END,
			error = $4, lease_token = NULL, lease_until = NULL, updated_at = NOW()
		WHERE company_id = $1 AND account_id = $2 AND status = 'running'
		  AND lease_token = $3 AND lease_until > NOW()
		RETURNING account_id
	`
	var id int64
	err := s.db.GetContext(ctx, &id, query, companyID, accountID, leaseToken, failure)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: first import lease no longer valid", domain.ErrConflict)
	}
	if err != nil {
		return mapPgError(fmt.Errorf("finish first Telegram import: %w", err))
	}
	return nil
}

func (s *TelegramSyncStorage) GetFirstImport(ctx context.Context, companyID, accountID int64) (domain.FirstImport, error) {
	var job domain.FirstImport
	if err := validateTelegramAccountIDs(companyID, accountID); err != nil {
		return job, err
	}
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return job, err
	}
	const query = `SELECT ` + firstImportColumns + ` FROM account_first_imports WHERE company_id = $1 AND account_id = $2`
	if err := s.db.GetContext(ctx, &job, query, companyID, accountID); err != nil {
		return job, mapPgError(fmt.Errorf("read first Telegram import: %w", err))
	}
	return job, nil
}

func (s *TelegramSyncStorage) RetryFirstImport(ctx context.Context, companyID, accountID int64) (domain.FirstImport, error) {
	var job domain.FirstImport
	if err := validateTelegramAccountIDs(companyID, accountID); err != nil {
		return job, err
	}
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return job, err
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return job, fmt.Errorf("begin first Telegram import retry: %w", err)
	}
	defer tx.Rollback()

	// Lock in the same order as ImportDialog before checking the job's state.
	const lockAccount = `SELECT status FROM accounts WHERE company_id = $1 AND id = $2 FOR UPDATE`
	var status domain.AccountStatus
	if err := tx.GetContext(ctx, &status, lockAccount, companyID, accountID); err != nil {
		return job, mapPgError(fmt.Errorf("lock account for first Telegram import retry: %w", err))
	}
	const lockJob = `SELECT ` + firstImportColumns + ` FROM account_first_imports WHERE company_id = $1 AND account_id = $2 FOR UPDATE`
	if err := tx.GetContext(ctx, &job, lockJob, companyID, accountID); err != nil {
		return job, mapPgError(fmt.Errorf("lock first Telegram import for retry: %w", err))
	}
	switch job.Status {
	case domain.FirstImportQueued, domain.FirstImportRunning:
		// Repeating a request does not start another import.
	case domain.FirstImportFailed:
		if status != domain.StatusActive {
			return domain.FirstImport{}, fmt.Errorf("%w: account must be active to retry first import", domain.ErrConflict)
		}
		const requeue = `
			UPDATE account_first_imports
			SET status = 'queued', error = '', updated_at = NOW()
			WHERE company_id = $1 AND account_id = $2
			RETURNING ` + firstImportColumns
		if err := tx.GetContext(ctx, &job, requeue, companyID, accountID); err != nil {
			return domain.FirstImport{}, mapPgError(fmt.Errorf("retry first Telegram import: %w", err))
		}
	default:
		return domain.FirstImport{}, fmt.Errorf("%w: first import has already succeeded", domain.ErrConflict)
	}
	if err := tx.Commit(); err != nil {
		return domain.FirstImport{}, mapPgError(fmt.Errorf("commit first Telegram import retry: %w", err))
	}
	return job, nil
}

func recordFirstImportProgress(ctx context.Context, tx *sqlx.Tx, companyID, accountID int64, newChat bool, newMessages int) error {
	if !newChat && newMessages == 0 {
		return nil
	}
	newChats := 0
	if newChat {
		newChats = 1
	}
	const query = `
		UPDATE account_first_imports
		SET new_chats = new_chats + $3, new_messages = new_messages + $4, updated_at = NOW()
		WHERE company_id = $1 AND account_id = $2 AND status = 'running'
	`
	if _, err := tx.ExecContext(ctx, query, companyID, accountID, newChats, newMessages); err != nil {
		return mapPgError(fmt.Errorf("record first Telegram import progress: %w", err))
	}
	return nil
}
