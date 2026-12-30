package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

// maxSearchOutboxErrorRunes bounds search_index_outbox.last_error.
const maxSearchOutboxErrorRunes = 500

// SearchStorage stores the search indexing outbox and serves PostgreSQL reads
// for message search (RFC 09). PostgreSQL stays the source of truth: every
// user-facing read is restricted to the company and, for a manager, to the
// accounts currently assigned to them.
type SearchStorage struct {
	db *sqlx.DB
}

func NewSearchStorage(db *sqlx.DB) *SearchStorage {
	return &SearchStorage{db: db}
}

// ListPersonalChatIDs excludes stale indexed documents before top-K ranking.
// LoadMessagesForSearch independently rechecks the current classification.
func (s *SearchStorage) ListPersonalChatIDs(ctx context.Context, companyID int64) ([]int64, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company id must be positive", domain.ErrValidation)
	}
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	const query = `
		SELECT p.chat_id
		FROM confirmed_personal_chats p
		JOIN accounts a ON a.id = p.account_id AND a.company_id = p.company_id
		WHERE p.company_id = $1 AND ($2::bigint IS NULL OR a.employee_id = $2)
		ORDER BY p.chat_id
	`
	ids := make([]int64, 0)
	if err := s.db.SelectContext(ctx, &ids, query, companyID, manager); err != nil {
		return nil, mapPgError(fmt.Errorf("list personal chat ids for search: %w", err))
	}
	return ids, nil
}

// ClaimOutboxBatch leases up to limit due events (next_retry_at <= now()) for
// the indexing worker. Claimed rows are moved lease ahead, so another claim does
// not return them until the lease expires; concurrent claimers skip locked rows.
// When more events are due than limit allows, new events (attempts = 0) are
// picked before retries, then the earliest next_retry_at and the lowest id.
// message_id is the stable queue key. Each lease gets a fresh BIGSERIAL id,
// so late CompleteOutbox/FailOutbox calls cannot affect a newer lease.
// A non-positive limit or lease is rejected with domain.ErrValidation. Events
// are returned ordered by id. The call is internal and does not check claims.
func (s *SearchStorage) ClaimOutboxBatch(ctx context.Context, limit int, lease time.Duration) ([]domain.SearchOutboxEvent, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("%w: outbox batch limit must be positive", domain.ErrValidation)
	}
	if lease <= 0 {
		return nil, fmt.Errorf("%w: outbox lease must be positive", domain.ErrValidation)
	}
	const query = `
		WITH picked AS (
			SELECT id
			FROM search_index_outbox
			WHERE next_retry_at <= now()
			ORDER BY (attempts > 0), next_retry_at, id
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		), claimed AS (
			UPDATE search_index_outbox AS o
			SET id = DEFAULT, next_retry_at = now() + $2::bigint * INTERVAL '1 microsecond'
			FROM picked
			WHERE o.id = picked.id
			RETURNING o.id, o.company_id, o.message_id, o.attempts
		)
		SELECT id, company_id, message_id, attempts
		FROM claimed
		ORDER BY id
	`
	events := make([]domain.SearchOutboxEvent, 0)
	if err := s.db.SelectContext(ctx, &events, query, limit, lease.Microseconds()); err != nil {
		return nil, mapPgError(fmt.Errorf("claim search outbox batch: %w", err))
	}
	return events, nil
}

// LoadSearchDocuments reads the documents to index for the given messages.
// company_id, account_id and chat_id come from PostgreSQL at call time; deleted
// and confirmed personal messages are absent. An empty input returns an empty
// slice without a query. The call is internal and does not check claims.
func (s *SearchStorage) LoadSearchDocuments(ctx context.Context, messageIDs []int64) ([]domain.SearchDocument, error) {
	docs := make([]domain.SearchDocument, 0, len(messageIDs))
	if len(messageIDs) == 0 {
		return docs, nil
	}
	const query = `
		SELECT m.id AS message_id, a.company_id, c.account_id, m.chat_id, m.sent_at, m.text
		FROM messages m
		JOIN chats c ON c.id = m.chat_id
		JOIN accounts a ON a.id = c.account_id
		WHERE m.id = ANY($1::bigint[]) ` + excludePersonalChatSQL + `
		ORDER BY m.id
	`
	if err := s.db.SelectContext(ctx, &docs, query, messageIDs); err != nil {
		return nil, mapPgError(fmt.Errorf("load search documents: %w", err))
	}
	return docs, nil
}

// CompleteOutbox deletes processed events. Ids that no longer exist (for
// example, removed together with their message) are ignored.
func (s *SearchStorage) CompleteOutbox(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	const query = `DELETE FROM search_index_outbox WHERE id = ANY($1::bigint[])`
	if _, err := s.db.ExecContext(ctx, query, ids); err != nil {
		return mapPgError(fmt.Errorf("complete search outbox events: %w", err))
	}
	return nil
}

// FailOutbox records a failed attempt: attempts is incremented, last_error is
// set to reason (at most 500 runes) and the event is postponed by
// min(5s * 2^attempts, 1h), where attempts is the value before this failure.
// The exponent is capped in SQL, so a large attempts value cannot overflow.
func (s *SearchStorage) FailOutbox(ctx context.Context, ids []int64, reason string) error {
	if len(ids) == 0 {
		return nil
	}
	const query = `
		UPDATE search_index_outbox
		SET attempts = LEAST(attempts::bigint + 1, 2147483647)::int,
		    last_error = NULLIF($2::text, ''),
		    next_retry_at = now() + LEAST(5 * power(2::double precision, LEAST(attempts, 16)), 3600) * INTERVAL '1 second'
		WHERE id = ANY($1::bigint[])
	`
	if _, err := s.db.ExecContext(ctx, query, ids, outboxErrorText(reason)); err != nil {
		return mapPgError(fmt.Errorf("fail search outbox events: %w", err))
	}
	return nil
}

// outboxErrorText makes reason storable in a TEXT column and bounds its length.
func outboxErrorText(reason string) string {
	reason = strings.ToValidUTF8(reason, string(utf8.RuneError))
	reason = strings.ReplaceAll(reason, "\x00", "")
	if utf8.RuneCountInString(reason) <= maxSearchOutboxErrorRunes {
		return reason
	}
	runes := 0
	for i := range reason {
		if runes == maxSearchOutboxErrorRunes {
			return reason[:i]
		}
		runes++
	}
	return reason
}

// EnqueueCompanyMessages puts working messages of the company into the indexing
// outbox. Only the company owner (or an internal caller without claims) may do
// it. Already queued messages are reset to be retried immediately, so repeated
// calls do not create duplicates. Adopt the insert's new id even on conflict
// to invalidate any in-flight lease before the next claim. Returns the number
// of inserted or reset events.
func (s *SearchStorage) EnqueueCompanyMessages(ctx context.Context, companyID int64) (int64, error) {
	if companyID <= 0 {
		return 0, fmt.Errorf("%w: company id must be positive", domain.ErrValidation)
	}
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return 0, err
	}
	const query = `
		INSERT INTO search_index_outbox (company_id, message_id)
		SELECT a.company_id, m.id
		FROM messages m
		JOIN chats c ON c.id = m.chat_id
		JOIN accounts a ON a.id = c.account_id
		WHERE a.company_id = $1 ` + excludePersonalChatSQL + `
		ON CONFLICT (message_id) DO UPDATE
		SET id = EXCLUDED.id, attempts = 0, next_retry_at = now(), last_error = NULL
	`
	res, err := s.db.ExecContext(ctx, query, companyID)
	if err != nil {
		return 0, mapPgError(fmt.Errorf("enqueue company messages for search: %w", err))
	}
	queued, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count enqueued search events: %w", err)
	}
	return queued, nil
}

// searchItemColumns selects domain.MessageSearchItem; snippet is the full text,
// the usecase shortens it.
const searchItemColumns = `
	SELECT m.chat_id, m.id AS message_id, c.account_id, COALESCE(ct.name, '') AS contact_name,
	       m.text AS snippet, m.sent_at
	FROM messages m
	JOIN chats c ON c.id = m.chat_id
	JOIN accounts a ON a.id = c.account_id
	LEFT JOIN contacts ct ON ct.id = c.contact_id AND ct.company_id = a.company_id
`

// LoadMessagesForSearch reloads search candidates from PostgreSQL. Only
// messages of the company are returned and, for a manager, only messages of
// accounts assigned to them at call time. Missing or inaccessible ids are
// silently dropped; the result is ordered by message id. An empty input
// returns an empty slice without a query.
func (s *SearchStorage) LoadMessagesForSearch(ctx context.Context, companyID int64, messageIDs []int64) ([]domain.MessageSearchItem, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company id must be positive", domain.ErrValidation)
	}
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	items := make([]domain.MessageSearchItem, 0, len(messageIDs))
	if len(messageIDs) == 0 {
		return items, nil
	}
	const query = searchItemColumns + `
		WHERE a.company_id = $1
		  AND m.id = ANY($2::bigint[])
		  AND ($3::bigint IS NULL OR a.employee_id = $3) ` + excludePersonalChatSQL + `
		ORDER BY m.id
	`
	if err := s.db.SelectContext(ctx, &items, query, companyID, messageIDs, manager); err != nil {
		return nil, mapPgError(fmt.Errorf("load messages for search: %w", err))
	}
	return items, nil
}

// SearchMessagesFallback is the PostgreSQL search used when OpenSearch is
// unavailable: a case-insensitive substring match (ILIKE with %, _ and \
// escaped, served by idx_messages_text_trgm). Results are restricted to the
// company and, for a manager, to their own accounts (q.EmployeeID is then
// ignored). AccountID, EmployeeID and ChatID narrow the result; From and To are
// inclusive UTC days applied to sent_at. Results are ordered by sent_at DESC,
// id DESC and limited to q.Limit (domain.DefaultSearchLimit when not positive).
// An empty query is rejected with domain.ErrValidation.
func (s *SearchStorage) SearchMessagesFallback(ctx context.Context, companyID int64, q domain.MessageSearchQuery) ([]domain.MessageSearchItem, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company id must be positive", domain.ErrValidation)
	}
	text := strings.TrimSpace(q.Query)
	if text == "" {
		return nil, fmt.Errorf("%w: search query must not be empty", domain.ErrValidation)
	}
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	employeeID := q.EmployeeID
	if manager != nil {
		employeeID = manager
	}
	limit := q.Limit
	if limit <= 0 {
		limit = domain.DefaultSearchLimit
	}

	var qb strings.Builder
	qb.WriteString(searchItemColumns)
	qb.WriteString("WHERE a.company_id = $1 AND m.text ILIKE $2 ESCAPE '\\'")
	qb.WriteString(excludePersonalChatSQL)
	args := []any{companyID, "%" + likeEscaper.Replace(text) + "%"}
	if employeeID != nil {
		args = append(args, *employeeID)
		fmt.Fprintf(&qb, " AND a.employee_id = $%d", len(args))
	}
	if q.AccountID != nil {
		args = append(args, *q.AccountID)
		fmt.Fprintf(&qb, " AND c.account_id = $%d", len(args))
	}
	if q.ChatID != nil {
		args = append(args, *q.ChatID)
		fmt.Fprintf(&qb, " AND m.chat_id = $%d", len(args))
	}
	if q.From != nil {
		args = append(args, utcDayStart(*q.From))
		fmt.Fprintf(&qb, " AND m.sent_at >= $%d", len(args))
	}
	if q.To != nil {
		// Same rule as /chats: the whole UTC day of To is included.
		args = append(args, utcDayStart(*q.To).AddDate(0, 0, 1))
		fmt.Fprintf(&qb, " AND m.sent_at < $%d", len(args))
	}
	args = append(args, limit)
	fmt.Fprintf(&qb, " ORDER BY m.sent_at DESC, m.id DESC LIMIT $%d", len(args))

	items := make([]domain.MessageSearchItem, 0)
	if err := s.db.SelectContext(ctx, &items, qb.String(), args...); err != nil {
		return nil, mapPgError(fmt.Errorf("search messages in PostgreSQL: %w", err))
	}
	return items, nil
}
