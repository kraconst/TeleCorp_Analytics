package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

var _ usecase.SummaryQueueRepository = (*ChatSummaryStorage)(nil)

const summaryEnqueueTimeout = 3 * time.Second

func (s *ChatSummaryStorage) EnqueueSummary(ctx context.Context, companyID, chatID int64) error {
	ctx, cancel := context.WithTimeout(ctx, summaryEnqueueTimeout)
	defer cancel()
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin summary enqueue: %w", err)
	}
	defer tx.Rollback()
	const lock = `
	SELECT c.id FROM chats c JOIN accounts a ON a.id=c.account_id
	WHERE a.company_id=$1 AND c.id=$2 FOR UPDATE OF c`
	var id int64
	if err := tx.GetContext(ctx, &id, lock, companyID, chatID); err != nil {
		return mapPgError(fmt.Errorf("lock summary chat: %w", err))
	}
	if err := enqueueSummaryLocked(ctx, tx, companyID, id); err != nil {
		return err
	}
	return mapPgError(tx.Commit())
}

// The caller has checked account ownership and holds the chat lock shared
// with personal chat confirmation. A running worker keeps its lease.
func enqueueSummaryLocked(ctx context.Context, tx *sqlx.Tx, companyID, chatID int64) error {
	personal, err := isPersonalChatLocked(ctx, tx, companyID, chatID)
	if err != nil || personal {
		return err
	}
	const query = `
	INSERT INTO summary_jobs (company_id, chat_id) VALUES ($1, $2)
	ON CONFLICT (company_id, chat_id) DO UPDATE SET
	    revision = summary_jobs.revision + 1, attempts = 0,
	    failed_at = NULL, available_at = NOW()`
	if _, err := tx.ExecContext(ctx, query, companyID, chatID); err != nil {
		return mapPgError(fmt.Errorf("enqueue summary: %w", err))
	}
	return nil
}

const pendingSummaries = `
	FROM summary_jobs j
	JOIN chats c ON c.id = j.chat_id
	JOIN accounts a ON a.id = c.account_id AND a.company_id = j.company_id
	WHERE j.failed_at IS NULL AND (j.lease_until IS NULL OR j.lease_until <= NOW())`

func (s *ChatSummaryStorage) SummaryQueueDepth(ctx context.Context) (int, error) {
	var depth int
	if err := s.db.GetContext(ctx, &depth, `SELECT count(*)`+pendingSummaries); err != nil {
		return 0, mapPgError(fmt.Errorf("count pending summaries: %w", err))
	}
	return depth, nil
}

func (s *ChatSummaryStorage) ClaimSummary(ctx context.Context, lease time.Duration) (*domain.SummaryJob, error) {
	if lease < time.Microsecond {
		return nil, domain.ErrValidation
	}
	const query = `
	WITH candidate AS (
	    SELECT j.company_id, j.chat_id` + pendingSummaries + `
	      AND j.available_at <= NOW()
	    ORDER BY j.available_at, j.company_id, j.chat_id
	    LIMIT 1 FOR UPDATE OF j SKIP LOCKED
	)
	UPDATE summary_jobs j SET lease_id = nextval('summary_job_lease_seq'),
	    lease_until = clock_timestamp() + $1::bigint * INTERVAL '1 microsecond'
	FROM candidate c WHERE j.company_id = c.company_id AND j.chat_id = c.chat_id
	RETURNING j.company_id, j.chat_id, j.revision, j.lease_id, j.attempts`
	var job domain.SummaryJob
	err := s.db.GetContext(ctx, &job, query, lease.Microseconds())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, mapPgError(fmt.Errorf("claim summary: %w", err))
	}
	return &job, nil
}

func (s *ChatSummaryStorage) RenewSummary(ctx context.Context, job domain.SummaryJob, lease time.Duration) error {
	if lease < time.Microsecond {
		return domain.ErrValidation
	}
	const query = `
	UPDATE summary_jobs SET lease_until = clock_timestamp() + $4::bigint * INTERVAL '1 microsecond'`
	return s.changeSummaryLease(ctx, job, false, query, lease.Microseconds())
}

func (s *ChatSummaryStorage) FinishSummary(ctx context.Context, job domain.SummaryJob, outcome domain.SummaryOutcome, delay time.Duration) error {
	if delay < 0 {
		return domain.ErrValidation
	}
	const release = `UPDATE summary_jobs SET lease_id = NULL, lease_until = NULL`
	switch outcome {
	case domain.SummaryDone:
		return s.changeSummaryLease(ctx, job, true, `DELETE FROM summary_jobs`)
	case domain.SummaryRetry:
		return s.changeSummaryLease(ctx, job, true, release+`,
	    attempts = attempts + 1, available_at = clock_timestamp() + $4::bigint * INTERVAL '1 microsecond'`, delay.Microseconds())
	case domain.SummaryFailed:
		return s.changeSummaryLease(ctx, job, true, release+`, failed_at = clock_timestamp()`)
	case domain.SummaryRelease:
		return s.changeSummaryLease(ctx, job, true, release)
	default:
		return domain.ErrValidation
	}
}

// Check expiry after acquiring the lock, including time spent waiting for
// an import. A newer revision survives every outcome of the previous one.
func (s *ChatSummaryStorage) changeSummaryLease(ctx context.Context, job domain.SummaryJob, finishing bool, query string, extra ...any) error {
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin summary lease update: %w", err)
	}
	defer tx.Rollback()
	const lock = `
	SELECT j.revision FROM summary_jobs j
	JOIN chats c ON c.id = j.chat_id
	JOIN accounts a ON a.id = c.account_id AND a.company_id = j.company_id
	WHERE j.company_id = $1 AND j.chat_id = $2 AND j.lease_id = $3
	FOR UPDATE OF j`
	args := []any{job.CompanyID, job.ChatID, job.LeaseID}
	var revision int64
	err = tx.GetContext(ctx, &revision, lock, args...)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ErrConflict
	}
	if err != nil {
		return mapPgError(fmt.Errorf("lock summary lease: %w", err))
	}
	if finishing && revision != job.Revision {
		query = `UPDATE summary_jobs SET lease_id = NULL, lease_until = NULL`
		extra = nil
	}
	const guard = `
	WHERE company_id = $1 AND chat_id = $2 AND lease_id = $3
	    AND lease_until > clock_timestamp() RETURNING revision`
	err = tx.GetContext(ctx, &revision, query+guard, append(args, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ErrConflict
	}
	if err != nil {
		return mapPgError(fmt.Errorf("update summary lease: %w", err))
	}
	return mapPgError(tx.Commit())
}
