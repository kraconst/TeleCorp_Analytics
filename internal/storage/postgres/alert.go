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

type AlertStorage struct {
	db *sqlx.DB
}

const alertColumns = `al.id, al.company_id, al.chat_id, al.type, al.created_at, al.resolved_at,
	al.rule_id, COALESCE(al.rule_name_snapshot, '') AS rule_name_snapshot,
	COALESCE(al.rule_condition_snapshot, '') AS rule_condition_snapshot`

func NewAlertStorage(db *sqlx.DB) *AlertStorage {
	return &AlertStorage{db: db}
}

func (s *AlertStorage) Create(ctx context.Context, alert domain.Alert) (int64, error) {
	if alert.Type == domain.AlertTypePersonalChat {
		return 0, domain.ErrValidation
	}
	if alert.CreatedAt.IsZero() {
		alert.CreatedAt = time.Now().UTC()
	}
	var id int64
	err := withChatAccess(ctx, s.db, alert.CompanyID, alert.ChatID, func(tx *sqlx.Tx) error {
		if err := lockAlertChat(ctx, tx, alert.ChatID); err != nil {
			return err
		}
		const query = `
			INSERT INTO alerts (company_id, chat_id, type, created_at)
			SELECT $1, $2, $3, $4
			WHERE NOT EXISTS (
				SELECT 1 FROM confirmed_personal_chats WHERE company_id = $1 AND chat_id = $2
			)
			ON CONFLICT (chat_id, type) WHERE resolved_at IS NULL AND type <> 'custom' DO NOTHING
			RETURNING id
		`
		err := tx.GetContext(ctx, &id, query, alert.CompanyID, alert.ChatID, alert.Type, alert.CreatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return mapPgError(fmt.Errorf("insert alert: %w", err))
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (s *AlertStorage) ExistsActive(ctx context.Context, companyID, chatID int64, alertType domain.AlertType) (bool, error) {
	managerID, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return false, err
	}
	const query = `
		SELECT EXISTS (
			SELECT 1
			FROM alerts al
			JOIN chats c ON c.id = al.chat_id
			JOIN accounts a ON a.id = c.account_id AND a.company_id = al.company_id
			WHERE al.company_id = $1 AND al.chat_id = $2 AND al.type = $3 AND al.resolved_at IS NULL
			  AND ($4::bigint IS NULL OR (a.employee_id = $4 AND al.type <> 'personal_chat'))
		)
	`
	var exists bool
	if err := s.db.GetContext(ctx, &exists, query, companyID, chatID, alertType, managerID); err != nil {
		return false, fmt.Errorf("check active alert exists: %w", err)
	}
	return exists, nil
}

func (s *AlertStorage) FindExpiredNoReplyChats(ctx context.Context) ([]domain.NoReplyChat, error) {
	const query = `
		SELECT a.company_id, c.id AS chat_id
		FROM chats c
		JOIN accounts a ON a.id = c.account_id
		JOIN companies comp ON comp.id = a.company_id
		WHERE c.awaiting_reply_since IS NOT NULL
		  AND comp.no_reply_threshold >= 0
		  AND NOW() - c.awaiting_reply_since > (comp.no_reply_threshold / 1000000000.0) * INTERVAL '1 second'
		  AND NOT EXISTS (
		      SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = a.company_id AND p.chat_id = c.id
		  )
		  AND NOT EXISTS (
		      SELECT 1
		      FROM alerts al
		      WHERE al.chat_id = c.id
		        AND al.type = $1
		        AND al.resolved_at IS NULL
		  )
		ORDER BY c.awaiting_reply_since ASC, c.id ASC
	`
	chats := make([]domain.NoReplyChat, 0)
	if err := s.db.SelectContext(ctx, &chats, query, domain.AlertTypeNoReply); err != nil {
		return nil, fmt.Errorf("find expired no_reply chats: %w", err)
	}
	return chats, nil
}

// CreateExpiredNoReply rechecks candidates while serializing with imports and AI closure.
func (s *AlertStorage) CreateExpiredNoReply(ctx context.Context, companyID, chatID int64, createdAt time.Time) (int64, error) {
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	var id int64
	err := withChatAccess(ctx, s.db, companyID, chatID, func(tx *sqlx.Tx) error {
		if err := lockAlertChat(ctx, tx, chatID); err != nil {
			return err
		}
		const query = `
			INSERT INTO alerts (company_id, chat_id, type, created_at)
			SELECT a.company_id, c.id, $3, $4
			FROM chats c
			JOIN accounts a ON a.id = c.account_id
			JOIN companies comp ON comp.id = a.company_id
			WHERE a.company_id = $1 AND c.id = $2
			  AND c.awaiting_reply_since IS NOT NULL
			  AND comp.no_reply_threshold >= 0
			  AND statement_timestamp() - c.awaiting_reply_since > (comp.no_reply_threshold / 1000000000.0) * INTERVAL '1 second'
			  AND NOT EXISTS (
			      SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = a.company_id AND p.chat_id = c.id
			  )
			ON CONFLICT (chat_id, type) WHERE resolved_at IS NULL AND type <> 'custom' DO NOTHING
			RETURNING id
		`
		err := tx.GetContext(ctx, &id, query, companyID, chatID, domain.AlertTypeNoReply, createdAt)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return mapPgError(fmt.Errorf("create expired reply alert: %w", err))
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// CloseClientReplyWait only applies a decision for the newest message visible
// after acquiring the chat lock shared with imports and no_reply creation.
func (s *AlertStorage) CloseClientReplyWait(ctx context.Context, companyID, chatID, analyzedMessageID int64) error {
	return withChatAccess(ctx, s.db, companyID, chatID, func(tx *sqlx.Tx) error {
		if err := lockAlertChat(ctx, tx, chatID); err != nil {
			return err
		}
		const query = `
			WITH newest AS (
				SELECT m.id, m.telegram_message_id
				FROM messages m
				WHERE m.chat_id = $2
				ORDER BY m.sent_at DESC, m.telegram_message_id DESC
				LIMIT 1
			), closed AS (
				UPDATE chats c
				SET awaiting_reply_since = NULL,
				    reply_wait_closed_through_telegram_id = newest.telegram_message_id
				FROM accounts a, newest
				WHERE c.id = $2 AND c.account_id = a.id AND a.company_id = $1 AND newest.id = $3
				  AND NOT EXISTS (
				      SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = a.company_id AND p.chat_id = c.id
				  )
				RETURNING c.id
			)
			UPDATE alerts al
			SET resolved_at = statement_timestamp()
			FROM closed
			WHERE al.company_id = $1 AND al.chat_id = closed.id
			  AND al.type = $4 AND al.resolved_at IS NULL
		`
		if _, err := tx.ExecContext(ctx, query, companyID, chatID, analyzedMessageID, domain.AlertTypeNoReply); err != nil {
			return mapPgError(fmt.Errorf("close client reply wait: %w", err))
		}
		return nil
	})
}

// Run dependent reads in a separate statement so that a lock wait cannot leave
// them using a READ COMMITTED snapshot from before the concurrent import.
func lockAlertChat(ctx context.Context, tx *sqlx.Tx, chatID int64) error {
	var lockedID int64
	if err := tx.GetContext(ctx, &lockedID, `SELECT id FROM chats WHERE id = $1 FOR UPDATE`, chatID); err != nil {
		return mapPgError(fmt.Errorf("lock chat for alert: %w", err))
	}
	return nil
}

func (s *AlertStorage) ListActiveByCompany(ctx context.Context, companyID int64) ([]domain.Alert, error) {
	managerID, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	const query = `
		SELECT ` + alertColumns + `
		FROM alerts al
		JOIN chats c ON c.id = al.chat_id
		JOIN accounts a ON a.id = c.account_id AND a.company_id = al.company_id
		WHERE al.company_id = $1 AND al.resolved_at IS NULL
		  AND ($2::bigint IS NULL OR (a.employee_id = $2 AND al.type <> 'personal_chat'))
		  AND (al.type = 'personal_chat' OR NOT EXISTS (
		      SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = al.company_id AND p.chat_id = al.chat_id
		  ))
		ORDER BY al.created_at DESC, al.id DESC
	`
	alerts := make([]domain.Alert, 0)
	if err := s.db.SelectContext(ctx, &alerts, query, companyID, managerID); err != nil {
		return nil, fmt.Errorf("list active alerts: %w", err)
	}
	return alerts, nil
}

func (s *AlertStorage) ListByCompany(ctx context.Context, companyID int64, filter domain.AlertFilter) ([]domain.Alert, error) {
	managerID, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}

	var resolvedClause string
	var orderClause string
	switch filter.Resolved {
	case "", domain.AlertResolvedFalse:
		resolvedClause = " AND al.resolved_at IS NULL"
		orderClause = " ORDER BY al.created_at DESC, al.id DESC"
	case domain.AlertResolvedTrue:
		resolvedClause = " AND al.resolved_at IS NOT NULL"
		orderClause = " ORDER BY al.resolved_at DESC, al.id DESC"
	case domain.AlertResolvedAll:
		orderClause = " ORDER BY al.created_at DESC, al.id DESC"
	default:
		return nil, fmt.Errorf("%w: invalid resolved filter", domain.ErrValidation)
	}

	var qb strings.Builder
	qb.WriteString(`SELECT ` + alertColumns + `
FROM alerts al
JOIN chats c ON c.id = al.chat_id
JOIN accounts a ON a.id = c.account_id AND a.company_id = al.company_id
WHERE al.company_id = $1
  AND ($2::bigint IS NULL OR (a.employee_id = $2 AND al.type <> 'personal_chat'))
  AND (al.type = 'personal_chat' OR NOT EXISTS (
      SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = al.company_id AND p.chat_id = al.chat_id
  ))`)
	qb.WriteString(resolvedClause)
	if isToolRead(ctx) {
		qb.WriteString(" AND al.type <> 'personal_chat'")
	}

	args := []any{companyID, managerID}
	if filter.Type != nil {
		args = append(args, string(*filter.Type))
		fmt.Fprintf(&qb, " AND al.type = $%d", len(args))
	}
	if filter.RuleID != nil {
		args = append(args, *filter.RuleID)
		fmt.Fprintf(&qb, " AND al.rule_id = $%d", len(args))
	}
	qb.WriteString(orderClause)

	alerts := make([]domain.Alert, 0)
	if err := s.db.SelectContext(ctx, &alerts, qb.String(), args...); err != nil {
		return nil, mapPgError(fmt.Errorf("list alerts by company: %w", err))
	}
	return alerts, nil
}

func (s *AlertStorage) Resolve(ctx context.Context, companyID, id int64) error {
	managerID, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin alert resolution: %w", err)
	}
	defer tx.Rollback()

	var alert struct {
		ChatID int64            `db:"chat_id"`
		Type   domain.AlertType `db:"type"`
	}
	const findChat = `SELECT chat_id, type FROM alerts
		WHERE company_id = $1 AND id = $2 AND ($3::bigint IS NULL OR type <> 'personal_chat')`
	if err := tx.GetContext(ctx, &alert, findChat, companyID, id, managerID); err != nil {
		return mapPgError(fmt.Errorf("find alert chat: %w", err))
	}
	if err := lockChatAccount(ctx, tx, companyID, alert.ChatID, managerID); err != nil {
		return err
	}
	if alert.Type == domain.AlertTypeCustom {
		if err := lockAlertChat(ctx, tx, alert.ChatID); err != nil {
			return err
		}
	}
	const query = `
		UPDATE alerts
		SET resolved_at = COALESCE(resolved_at, CASE WHEN type = 'custom' THEN statement_timestamp() ELSE NOW() END)
		WHERE company_id = $1 AND id = $2 AND chat_id = $3
		RETURNING id
	`
	var resolvedID int64
	if err := tx.GetContext(ctx, &resolvedID, query, companyID, id, alert.ChatID); err != nil {
		return mapPgError(fmt.Errorf("resolve alert: %w", err))
	}
	if err := tx.Commit(); err != nil {
		return mapPgError(fmt.Errorf("commit alert resolution: %w", err))
	}
	return nil
}
