package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

var likeEscaper = strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_")

func utcDayStart(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

type ChatStorage struct {
	db *sqlx.DB
}

func NewChatStorage(db *sqlx.DB) *ChatStorage {
	return &ChatStorage{db: db}
}

// Create inserts a new chat with default fallbacks and returns the generated ID.
func (s *ChatStorage) Create(ctx context.Context, chat domain.Chat) (int64, error) {
	status := chat.Status
	if status == "" {
		status = domain.ChatStatusNewLead
	}
	source := chat.StatusSource
	if source == "" {
		source = domain.StatusSourceAuto
	}
	priority := chat.Priority
	if priority == "" {
		priority = domain.ChatPriorityNormal
	}
	lastMessageAt := chat.LastMessageAt
	if lastMessageAt.IsZero() {
		lastMessageAt = time.Now().UTC()
	}

	query := `
		INSERT INTO chats (
			account_id, contact_id, status, status_source, priority,
			last_message_at, awaiting_reply_since, unread_count
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id
	`
	var id int64
	err := s.db.QueryRowContext(ctx, query,
		chat.AccountID,
		chat.ContactID,
		status,
		source,
		priority,
		lastMessageAt,
		chat.AwaitingReplySince,
		chat.UnreadCount,
	).Scan(&id)
	if err != nil {
		return 0, mapPgError(fmt.Errorf("insert chat: %w", err))
	}
	return id, nil
}

// GetByID returns a chat by ID or domain.ErrNotFound if not found.
func (s *ChatStorage) GetByID(ctx context.Context, id int64) (*domain.Chat, error) {
	if claims, ok := domain.AuthClaimsFrom(ctx); ok {
		return s.getByAuthorizedID(ctx, claims.CompanyID, id)
	}
	query := `
		SELECT id, account_id, contact_id, status, status_source, priority,
		       last_message_at, awaiting_reply_since, unread_count
		FROM chats
		WHERE id = $1
	`
	var chat domain.Chat
	err := s.db.GetContext(ctx, &chat, query, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("select chat by id: %w", err)
	}
	return &chat, nil
}

func (s *ChatStorage) getByAuthorizedID(ctx context.Context, companyID, id int64) (*domain.Chat, error) {
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	const query = `
		SELECT c.id, c.account_id, c.contact_id, c.status, c.status_source, c.priority,
		       c.last_message_at, c.awaiting_reply_since, c.unread_count, a.employee_id
		FROM chats c JOIN accounts a ON a.id = c.account_id
		WHERE c.id = $1 AND a.company_id = $2
	`
	var row struct {
		domain.Chat
		AssignedEmployeeID int64 `db:"employee_id"`
	}
	if err := s.db.GetContext(ctx, &row, query, id, companyID); err != nil {
		return nil, mapPgError(fmt.Errorf("select company chat by id: %w", err))
	}
	if manager != nil && row.AssignedEmployeeID != *manager {
		return nil, domain.ErrForbidden
	}
	return &row.Chat, nil
}

// ListByCompany joins accounts to filter by company and optional employee and status.
func (s *ChatStorage) ListByCompany(ctx context.Context, companyID int64, status *domain.ChatStatus, employeeID *int64) ([]domain.Chat, error) {
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if manager != nil {
		employeeID = manager
	}
	query := `
		SELECT c.id, c.account_id, c.contact_id, c.status, c.status_source, c.priority,
		       c.last_message_at, c.awaiting_reply_since, c.unread_count
		FROM chats c
		JOIN accounts a ON c.account_id = a.id
		WHERE a.company_id = $1
		  AND ($2::varchar IS NULL OR c.status = $2)
		  AND ($3::bigint IS NULL OR a.employee_id = $3)
		ORDER BY c.last_message_at DESC, c.id DESC
	`
	var statusVal *string
	if status != nil {
		str := string(*status)
		statusVal = &str
	}

	chats := make([]domain.Chat, 0)
	err = s.db.SelectContext(ctx, &chats, query, companyID, statusVal, employeeID)
	if err != nil {
		return nil, fmt.Errorf("list chats by company: %w", err)
	}
	return chats, nil
}

// Queries using this predicate join chats c to accounts a.
const excludePersonalChatSQL = ` AND NOT EXISTS (
	SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = a.company_id AND p.chat_id = c.id
)`

func isToolRead(ctx context.Context) bool {
	source, _ := domain.AccessSourceFrom(ctx)
	return source == domain.AccessSourceAssistant || source == domain.AccessSourceMCP
}

// ListByFilter returns company chats matching optional filters, search query, sorting, and pagination.
func (s *ChatStorage) ListByFilter(ctx context.Context, filter domain.ChatFilter) ([]domain.Chat, error) {
	manager, err := domain.ManagerEmployee(ctx, filter.CompanyID)
	if err != nil {
		return nil, err
	}
	if manager != nil {
		filter.EmployeeID = manager
	}
	var qb strings.Builder
	qb.WriteString(`SELECT c.id, c.account_id, c.contact_id, c.status, c.status_source, c.priority,
       c.last_message_at, c.awaiting_reply_since, c.unread_count,
       COALESCE(lm.text, '') AS last_message_text, ` + activeChatTagsJSON + ` AS tags_json
FROM chats c
JOIN accounts a ON c.account_id = a.id
JOIN contacts ct ON c.contact_id = ct.id AND ct.company_id = a.company_id
LEFT JOIN LATERAL (
    SELECT m.text
    FROM messages m
    WHERE m.chat_id = c.id
    ORDER BY m.sent_at DESC, m.telegram_message_id DESC
    LIMIT 1
) lm ON TRUE`)
	if filter.UnansweredOnly {
		qb.WriteString("\nJOIN companies comp ON comp.id = a.company_id")
	}
	qb.WriteString("\nWHERE a.company_id = $1")

	args := []any{filter.CompanyID}

	if filter.Status != nil {
		args = append(args, string(*filter.Status))
		fmt.Fprintf(&qb, " AND c.status = $%d", len(args))
	}
	if filter.EmployeeID != nil {
		args = append(args, *filter.EmployeeID)
		fmt.Fprintf(&qb, " AND a.employee_id = $%d", len(args))
	}
	if filter.AccountID != nil {
		args = append(args, *filter.AccountID)
		fmt.Fprintf(&qb, " AND c.account_id = $%d", len(args))
	}
	if filter.Priority != nil {
		args = append(args, string(*filter.Priority))
		fmt.Fprintf(&qb, " AND c.priority = $%d", len(args))
	}
	const hasTag = `EXISTS (
		SELECT 1 FROM chat_tags ctg JOIN tags t ON t.id = ctg.tag_id AND t.company_id = a.company_id
		WHERE ctg.chat_id = c.id AND ctg.state = 'active' AND t.slug = $%d
	)`
	for _, slug := range filter.Tags {
		args = append(args, slug)
		fmt.Fprintf(&qb, " AND "+hasTag, len(args))
	}
	for _, slug := range filter.ExcludeTags {
		args = append(args, slug)
		fmt.Fprintf(&qb, " AND NOT "+hasTag, len(args))
	}
	if filter.UnansweredOnly {
		qb.WriteString(" AND c.awaiting_reply_since IS NOT NULL AND comp.no_reply_threshold >= 0 AND NOW() - c.awaiting_reply_since > (comp.no_reply_threshold / 1000000000.0) * INTERVAL '1 second'")
	}
	if filter.UnansweredOnly || filter.ProblematicOnly || strings.TrimSpace(filter.Query) != "" || isToolRead(ctx) {
		qb.WriteString(excludePersonalChatSQL)
	}
	if filter.From != nil {
		args = append(args, utcDayStart(*filter.From))
		fmt.Fprintf(&qb, " AND c.last_message_at >= $%d", len(args))
	}
	if filter.To != nil {
		// Normalize to UTC calendar day-start and add one day so the exclusive upper bound
		// (< to+1d 00:00:00Z) covers the entire UTC day even for non-midnight timestamps.
		args = append(args, utcDayStart(*filter.To).AddDate(0, 0, 1))
		fmt.Fprintf(&qb, " AND c.last_message_at < $%d", len(args))
	}
	if filter.ProblematicOnly {
		qb.WriteString(" AND (EXISTS (SELECT 1 FROM alerts al WHERE al.chat_id = c.id AND al.company_id = a.company_id AND al.type <> 'personal_chat' AND al.resolved_at IS NULL) OR c.status IN ('unhappy', 'lost', 'action_required') OR EXISTS (SELECT 1 FROM chat_summaries cs WHERE cs.chat_id = c.id AND cs.risk = 'high'))")
	}
	if q := strings.TrimSpace(filter.Query); q != "" {
		pattern := "%" + likeEscaper.Replace(q) + "%"
		args = append(args, pattern)
		idx := len(args)
		fmt.Fprintf(&qb,
			" AND (ct.name ILIKE $%d ESCAPE '\\' OR ct.username ILIKE $%d ESCAPE '\\' OR EXISTS (SELECT 1 FROM messages m WHERE m.chat_id = c.id AND m.text ILIKE $%d ESCAPE '\\'))",
			idx, idx, idx,
		)
	}

	switch filter.SortBy {
	case domain.ChatSortAwaitingReply:
		qb.WriteString(` ORDER BY CASE WHEN EXISTS (
			SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = a.company_id AND p.chat_id = c.id
		) THEN NULL ELSE c.awaiting_reply_since END ASC NULLS LAST, c.id DESC`)
	default:
		qb.WriteString(" ORDER BY c.last_message_at DESC, c.id DESC")
	}

	if filter.Limit > 0 {
		args = append(args, filter.Limit)
		fmt.Fprintf(&qb, " LIMIT $%d", len(args))
	}
	if filter.Offset > 0 {
		args = append(args, filter.Offset)
		fmt.Fprintf(&qb, " OFFSET $%d", len(args))
	}

	var rows []struct {
		domain.Chat
		TagsJSON []byte `db:"tags_json"`
	}
	if err := s.db.SelectContext(ctx, &rows, qb.String(), args...); err != nil {
		return nil, mapPgError(fmt.Errorf("list chats by filter: %w", err))
	}
	chats := make([]domain.Chat, 0, len(rows))
	for _, row := range rows {
		tags, err := decodeChatTags(row.TagsJSON)
		if err != nil {
			return nil, err
		}
		row.Chat.Tags = tags
		chats = append(chats, row.Chat)
	}
	return chats, nil
}

// UpdateStatus updates chat status and source, returning domain.ErrNotFound if no rows matched.
func (s *ChatStorage) UpdateStatus(ctx context.Context, companyID, id int64, status domain.ChatStatus, source domain.StatusSource) error {
	return withChatAccess(ctx, s.db, companyID, id, func(tx *sqlx.Tx) error {
		const query = `
			UPDATE chats c
			SET status = $1, status_source = $2
			FROM accounts a
			WHERE c.id = $3 AND a.id = c.account_id AND a.company_id = $4
			RETURNING c.id
		`
		var updatedID int64
		if err := tx.GetContext(ctx, &updatedID, query, status, source, id, companyID); err != nil {
			return mapPgError(fmt.Errorf("update chat status: %w", err))
		}
		return nil
	})
}

// UpdateAutoStatus leaves a manually assigned status intact for an authorized chat.
func (s *ChatStorage) UpdateAutoStatus(ctx context.Context, companyID, chatID int64, status domain.ChatStatus) error {
	return s.updateAutoStatus(ctx, companyID, chatID, nil, status)
}

// UpdateAutoStatusForMessage ignores delayed classifications after newer messages arrive.
func (s *ChatStorage) UpdateAutoStatusForMessage(ctx context.Context, companyID, chatID, messageID int64, status domain.ChatStatus) error {
	return s.updateAutoStatus(ctx, companyID, chatID, &messageID, status)
}

func (s *ChatStorage) updateAutoStatus(ctx context.Context, companyID, chatID int64, messageID *int64, status domain.ChatStatus) error {
	return withChatAccess(ctx, s.db, companyID, chatID, func(tx *sqlx.Tx) error {
		if err := lockAlertChat(ctx, tx, chatID); err != nil {
			return err
		}
		if messageID != nil {
			const latest = `SELECT EXISTS (
				SELECT 1 WHERE $2 = (SELECT id FROM messages WHERE chat_id = $1
					ORDER BY sent_at DESC, telegram_message_id DESC LIMIT 1))`
			var current bool
			if err := tx.GetContext(ctx, &current, latest, chatID, *messageID); err != nil {
				return mapPgError(fmt.Errorf("check auto status message: %w", err))
			}
			if !current {
				return nil
			}
		}
		const query = `
			UPDATE chats c
			SET status = $1, status_source = 'auto'
			FROM accounts a
			WHERE c.id = $2
			  AND c.account_id = a.id
			  AND a.company_id = $3
			  AND c.status_source != 'manual'
			  AND NOT EXISTS (
			      SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = a.company_id AND p.chat_id = c.id
			  )
		`
		if _, err := tx.ExecContext(ctx, query, status, chatID, companyID); err != nil {
			return mapPgError(fmt.Errorf("update auto chat status: %w", err))
		}
		return nil
	})
}
