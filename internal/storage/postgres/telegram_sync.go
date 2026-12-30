package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type TelegramSyncStorage struct {
	db           *sqlx.DB
	searchOutbox bool
	summaryQueue bool
}

var _ usecase.SyncRepository = (*TelegramSyncStorage)(nil)

func NewTelegramSyncStorage(db *sqlx.DB) *TelegramSyncStorage {
	return &TelegramSyncStorage{db: db}
}

// EnableSearchOutbox makes ImportDialog add every newly inserted message to
// search_index_outbox in the same transaction (RFC 09). It is disabled by
// default and must be called during assembly, before the storage is used.
func (s *TelegramSyncStorage) EnableSearchOutbox() {
	s.searchOutbox = true
}

// EnableSummaryQueue enables transactional scheduling at assembly time.
func (s *TelegramSyncStorage) EnableSummaryQueue() {
	s.summaryQueue = true
}

type syncAccountRow struct {
	CompanyID int64 `db:"company_id"`
	AccountID int64 `db:"id"`
}

func (s *TelegramSyncStorage) ListSyncAccounts(ctx context.Context) ([]usecase.SyncAccountRef, error) {
	const query = `
		SELECT a.company_id, a.id
		FROM accounts a
		WHERE a.status = $1 AND octet_length(a.session) > 0
		  AND NOT EXISTS (
			SELECT 1 FROM account_first_imports i
			WHERE i.company_id = a.company_id AND i.account_id = a.id
			  AND i.status <> 'succeeded'
		  )
		ORDER BY a.company_id, a.id
	`
	var rows []syncAccountRow
	if err := s.db.SelectContext(ctx, &rows, query, domain.StatusActive); err != nil {
		return nil, mapPgError(fmt.Errorf("list Telegram sync accounts: %w", err))
	}
	accounts := make([]usecase.SyncAccountRef, 0, len(rows))
	for _, row := range rows {
		accounts = append(accounts, usecase.SyncAccountRef{
			CompanyID: row.CompanyID,
			AccountID: row.AccountID,
		})
	}
	return accounts, nil
}

func (s *TelegramSyncStorage) SyncAccountStatus(ctx context.Context, companyID, accountID int64) (domain.AccountStatus, error) {
	const query = `SELECT status FROM accounts WHERE company_id = $1 AND id = $2`
	var status domain.AccountStatus
	if err := s.db.GetContext(ctx, &status, query, companyID, accountID); err != nil {
		return "", mapPgError(fmt.Errorf("read Telegram sync account status: %w", err))
	}
	return status, nil
}

func (s *TelegramSyncStorage) DialogCheckpoint(ctx context.Context, companyID, accountID, telegramUserID int64) (int64, error) {
	const query = `
		SELECT COALESCE((
			SELECT MAX(m.telegram_message_id)
			FROM contacts AS contact
			JOIN chats AS chat ON chat.contact_id = contact.id AND chat.account_id = account.id
			JOIN messages AS m ON m.chat_id = chat.id
			WHERE contact.company_id = account.company_id AND contact.telegram_user_id = $3
		), 0)
		FROM accounts AS account
		WHERE account.company_id = $1 AND account.id = $2
	`
	var checkpoint int64
	if err := s.db.GetContext(ctx, &checkpoint, query, companyID, accountID, telegramUserID); err != nil {
		return 0, mapPgError(fmt.Errorf("read Telegram dialog checkpoint: %w", err))
	}
	return checkpoint, nil
}

func (s *TelegramSyncStorage) ImportDialog(ctx context.Context, companyID, accountID int64, dialog usecase.TelegramDialog, messages []domain.Message) (usecase.SyncDialogResult, error) {
	var result usecase.SyncDialogResult
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return result, fmt.Errorf("begin Telegram dialog import: %w", err)
	}
	defer tx.Rollback()

	location, err := lockSyncAccount(ctx, tx, companyID, accountID)
	if err != nil {
		return result, err
	}
	contactID, newContact, err := importTelegramContact(ctx, tx, companyID, dialog)
	if err != nil {
		return result, err
	}
	chatID, newChat, err := importTelegramChat(ctx, tx, accountID, contactID)
	if err != nil {
		return result, err
	}
	inserted, last, err := importTelegramMessages(ctx, tx, companyID, accountID, chatID, location, newContact, s.searchOutbox, messages)
	if err != nil {
		return result, err
	}
	if err := updateTelegramChat(ctx, tx, chatID, dialog.UnreadCount, inserted > 0); err != nil {
		return result, err
	}
	if inserted > 0 {
		if s.summaryQueue {
			queueCtx, cancel := context.WithTimeout(ctx, summaryEnqueueTimeout)
			err := enqueueSummaryLocked(queueCtx, tx, companyID, chatID)
			cancel()
			if err != nil {
				return result, err
			}
		}
		const query = `UPDATE accounts SET last_activity_at = GREATEST(last_activity_at, $3) WHERE company_id = $1 AND id = $2`
		if _, err := tx.ExecContext(ctx, query, companyID, accountID, last); err != nil {
			return result, mapPgError(fmt.Errorf("update Telegram account activity: %w", err))
		}
	}
	if err := recordFirstImportProgress(ctx, tx, companyID, accountID, newChat, inserted); err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, mapPgError(fmt.Errorf("commit Telegram dialog import: %w", err))
	}
	return usecase.SyncDialogResult{ChatID: chatID, NewChat: newChat, NewMessages: inserted}, nil
}

func lockSyncAccount(ctx context.Context, tx *sqlx.Tx, companyID, accountID int64) (*time.Location, error) {
	const query = `
		SELECT account.status, company.timezone
		FROM accounts AS account
		JOIN companies AS company ON company.id = account.company_id
		WHERE account.company_id = $1 AND account.id = $2
		FOR UPDATE OF account
	`
	var status domain.AccountStatus
	var timezone string
	if err := tx.QueryRowxContext(ctx, query, companyID, accountID).Scan(&status, &timezone); err != nil {
		return nil, mapPgError(fmt.Errorf("lock Telegram sync account: %w", err))
	}
	if status != domain.StatusActive {
		return nil, fmt.Errorf("%w: Telegram account is not active", domain.ErrConflict)
	}
	location, err := time.LoadLocation(timezone)
	if err != nil || timezone == "" || timezone == "Local" {
		return nil, fmt.Errorf("%w: invalid company timezone", domain.ErrValidation)
	}
	return location, nil
}

func importTelegramContact(ctx context.Context, tx *sqlx.Tx, companyID int64, dialog usecase.TelegramDialog) (int64, bool, error) {
	const insert = `
		INSERT INTO contacts (company_id, telegram_user_id, name, username)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (company_id, telegram_user_id) DO NOTHING
		RETURNING id
	`
	var id int64
	err := tx.QueryRowxContext(ctx, insert, companyID, dialog.TelegramUserID, dialog.Name, dialog.Username).Scan(&id)
	if err == nil {
		return id, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, mapPgError(fmt.Errorf("insert Telegram contact: %w", err))
	}
	const update = `
		UPDATE contacts SET name = $3, username = $4
		WHERE company_id = $1 AND telegram_user_id = $2
		RETURNING id
	`
	if err := tx.QueryRowxContext(ctx, update, companyID, dialog.TelegramUserID, dialog.Name, dialog.Username).Scan(&id); err != nil {
		return 0, false, mapPgError(fmt.Errorf("refresh Telegram contact: %w", err))
	}
	return id, false, nil
}

func importTelegramChat(ctx context.Context, tx *sqlx.Tx, accountID, contactID int64) (int64, bool, error) {
	const insert = `
		INSERT INTO chats (account_id, contact_id)
		VALUES ($1, $2)
		ON CONFLICT (account_id, contact_id) DO NOTHING
		RETURNING id
	`
	var id int64
	err := tx.GetContext(ctx, &id, insert, accountID, contactID)
	if err == nil {
		return id, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, mapPgError(fmt.Errorf("insert Telegram chat: %w", err))
	}
	const selectChat = `SELECT id FROM chats WHERE account_id = $1 AND contact_id = $2 FOR UPDATE`
	if err := tx.GetContext(ctx, &id, selectChat, accountID, contactID); err != nil {
		return 0, false, mapPgError(fmt.Errorf("lock Telegram chat: %w", err))
	}
	return id, false, nil
}

func importTelegramMessages(ctx context.Context, tx *sqlx.Tx, companyID, accountID, chatID int64, location *time.Location, newContact, searchOutbox bool, messages []domain.Message) (int, time.Time, error) {
	// importTelegramChat holds the chat lock until commit. Check once per batch,
	// so confirmation cannot race the enqueue decision for individual messages.
	if searchOutbox && len(messages) > 0 {
		personal, err := isPersonalChatLocked(ctx, tx, companyID, chatID)
		if err != nil {
			return 0, time.Time{}, err
		}
		searchOutbox = !personal
	}
	var first, last time.Time
	var insertedIDs []int64
	daily := make(map[string]*domain.AccountDailyStats)
	for _, msg := range messages {
		msg.ChatID = chatID
		id, err := insertMessage(ctx, tx, msg)
		if err != nil {
			return 0, time.Time{}, err
		}
		if id == 0 {
			continue
		}
		if searchOutbox {
			if err := enqueueSearchMessage(ctx, tx, companyID, id); err != nil {
				return 0, time.Time{}, err
			}
		}
		insertedIDs = append(insertedIDs, id)
		if first.IsZero() || msg.SentAt.Before(first) {
			first = msg.SentAt
		}
		if last.IsZero() || msg.SentAt.After(last) {
			last = msg.SentAt
		}
		stats := syncDayStats(daily, msg.SentAt.In(location))
		if msg.Direction == domain.MessageDirectionIn {
			stats.MessagesIn++
		} else {
			stats.MessagesOut++
		}
	}
	// A pending personal suggestion belongs to the previous conversation.
	// Under the chat lock, expire it only if this batch advanced the latest
	// message. Replayed messages and backfills must leave it intact.
	if len(insertedIDs) > 0 && !newContact {
		const expireSuggestion = `
			DELETE FROM chat_tags ct USING tags t, chats c, accounts a
			WHERE ct.chat_id = $2 AND ct.source = 'auto' AND ct.state = 'suggested'
			  AND t.id = ct.tag_id AND t.company_id = $1 AND t.slug = $3
			  AND c.id = ct.chat_id AND a.id = c.account_id AND a.company_id = $1
			  AND (SELECT m.id FROM messages m WHERE m.chat_id = ct.chat_id
			       ORDER BY m.sent_at DESC, m.telegram_message_id DESC LIMIT 1) = ANY($4::bigint[])`
		if _, err := tx.ExecContext(ctx, expireSuggestion, companyID, chatID, domain.PersonalChatTagSlug, insertedIDs); err != nil {
			return 0, time.Time{}, mapPgError(fmt.Errorf("expire personal chat suggestion: %w", err))
		}
	}
	if newContact {
		if first.IsZero() {
			first = time.Now()
		}
		syncDayStats(daily, first.In(location)).NewContacts++
	}
	days := make([]string, 0, len(daily))
	for day := range daily {
		days = append(days, day)
	}
	sort.Strings(days)
	for _, day := range days {
		stats := daily[day]
		if err := incrementAccountDailyStats(ctx, tx, accountID, stats.Day, stats.MessagesIn, stats.MessagesOut, stats.NewContacts); err != nil {
			return 0, time.Time{}, err
		}
	}
	if len(days) > 0 {
		if err := refreshAccountDailyMetrics(ctx, tx, accountID, chatID, days, location); err != nil {
			return 0, time.Time{}, err
		}
	}
	return len(insertedIDs), last, nil
}

// enqueueSearchMessage queues a freshly inserted message for search indexing
// inside the import transaction, so a rolled back import leaves no event.
func enqueueSearchMessage(ctx context.Context, tx *sqlx.Tx, companyID, messageID int64) error {
	const query = `
		INSERT INTO search_index_outbox (company_id, message_id)
		VALUES ($1, $2)
		ON CONFLICT (message_id) DO NOTHING
	`
	if _, err := tx.ExecContext(ctx, query, companyID, messageID); err != nil {
		return mapPgError(fmt.Errorf("enqueue message for search indexing: %w", err))
	}
	return nil
}

func refreshAccountDailyMetrics(ctx context.Context, tx *sqlx.Tx, accountID, chatID int64, days []string, location *time.Location) error {
	// Backfills can change the first subsequent reply in this chat. Later
	// replies start independent bursts. Probe once per changed day and only
	// extend the account-wide scan when a reply actually exists.
	const query = `
		WITH changed AS (
			SELECT unnest(string_to_array($3, ',')::date[]) AS day
		), affected AS (
			SELECT day FROM changed
			UNION
			SELECT reply.day FROM changed d
			CROSS JOIN LATERAL (
				SELECT (m.sent_at AT TIME ZONE $4)::date AS day
				FROM messages m
				WHERE m.chat_id = $2 AND m.direction = 'out'
				  AND m.sent_at >= (d.day::timestamp AT TIME ZONE $4)
				  AND m.sent_at < ((d.day + 31)::timestamp AT TIME ZONE $4)
				  AND (m.sent_at AT TIME ZONE $4)::date BETWEEN d.day + 1 AND d.day + 30
				ORDER BY m.sent_at LIMIT 1
			) reply
		), message_context AS (
			SELECT c.account_id, m.chat_id, m.telegram_message_id, m.direction, m.sent_at,
			       (m.sent_at AT TIME ZONE $4)::date AS day
			FROM messages m
			JOIN chats c ON c.id = m.chat_id
			WHERE c.account_id = $1
			  AND m.sent_at >= (((SELECT MIN(day) FROM affected) - 31)::timestamp AT TIME ZONE $4)
			  AND m.sent_at < (((SELECT MAX(day) FROM affected) + 1)::timestamp AT TIME ZONE $4)
			  AND (m.sent_at AT TIME ZONE $4)::date >= (SELECT MIN(day) FROM affected) - 30
		), ` + responseDurationsCTE + `, day_metrics AS (
			SELECT
				cm.day,
				cm.day IN (SELECT day FROM changed) AS imported,
				COUNT(*) FILTER (WHERE cm.direction = 'in') AS messages_in,
				COUNT(*) FILTER (WHERE cm.direction = 'out') AS messages_out,
				COUNT(DISTINCT cm.chat_id) AS active_chats,
				COALESCE(AVG(EXTRACT(EPOCH FROM cm.duration) * 1000000000), 0)::BIGINT AS avg_response_time,
				COUNT(cm.duration) AS response_count
			FROM responses cm
			WHERE cm.day IN (SELECT day FROM affected)
			GROUP BY cm.day
		)
		UPDATE account_daily_stats ads
		SET active_chats = CASE WHEN dm.imported THEN dm.active_chats ELSE ads.active_chats END,
		    avg_response_time = dm.avg_response_time,
		    response_count = dm.response_count
		FROM day_metrics dm
		WHERE ads.account_id = $1 AND ads.day = dm.day
		  -- Preserve legacy aggregates when a later reply has only partial history.
		  AND (dm.imported OR (ads.messages_in = dm.messages_in AND ads.messages_out = dm.messages_out))
	`
	if _, err := tx.ExecContext(ctx, query, accountID, chatID, strings.Join(days, ","), location.String()); err != nil {
		return mapPgError(fmt.Errorf("refresh account daily metrics: %w", err))
	}
	return nil
}

func syncDayStats(daily map[string]*domain.AccountDailyStats, localTime time.Time) *domain.AccountDailyStats {
	day := localTime.Format(time.DateOnly)
	stats := daily[day]
	if stats == nil {
		stats = &domain.AccountDailyStats{Day: localTime}
		daily[day] = stats
	}
	return stats
}

func updateTelegramChat(ctx context.Context, tx *sqlx.Tx, chatID int64, unreadCount int, historyChanged bool) error {
	query := `UPDATE chats SET unread_count = $2 WHERE id = $1`
	if historyChanged {
		query = `
			WITH last_outgoing AS (
				SELECT sent_at, telegram_message_id
				FROM messages
				WHERE chat_id = $1 AND direction = 'out'
				ORDER BY sent_at DESC, telegram_message_id DESC
				LIMIT 1
			), history AS (
				SELECT MAX(m.sent_at) AS latest,
					MIN(m.sent_at) FILTER (WHERE m.direction = 'in'
						AND (o.telegram_message_id IS NULL OR (m.sent_at, m.telegram_message_id) > (o.sent_at, o.telegram_message_id))
						AND (boundary.telegram_message_id IS NULL OR
						     (m.sent_at, m.telegram_message_id) > (boundary.sent_at, boundary.telegram_message_id))) AS awaiting
				FROM messages AS m
				JOIN chats c ON c.id = m.chat_id
				LEFT JOIN last_outgoing AS o ON true
				LEFT JOIN messages boundary ON boundary.chat_id = m.chat_id
				                           AND boundary.telegram_message_id = c.reply_wait_closed_through_telegram_id
				WHERE m.chat_id = $1
			)
			UPDATE chats SET unread_count = $2, last_message_at = history.latest, awaiting_reply_since = history.awaiting
			FROM history WHERE chats.id = $1
		`
	}
	if _, err := tx.ExecContext(ctx, query, chatID, unreadCount); err != nil {
		return mapPgError(fmt.Errorf("update Telegram chat metadata: %w", err))
	}
	return nil
}
