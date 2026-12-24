package postgres

import (
	"context"
	"fmt"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

func (s *ChatStorage) IsConfirmedPersonalChat(ctx context.Context, companyID, chatID int64) (bool, error) {
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return false, err
	}
	const query = `
		SELECT a.employee_id, EXISTS (
			SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = a.company_id AND p.chat_id = c.id
		) AS personal
		FROM chats c JOIN accounts a ON a.id = c.account_id
		WHERE a.company_id = $1 AND c.id = $2
	`
	var row struct {
		EmployeeID int64 `db:"employee_id"`
		Personal   bool  `db:"personal"`
	}
	if err := s.db.GetContext(ctx, &row, query, companyID, chatID); err != nil {
		return false, mapPgError(fmt.Errorf("get chat classification: %w", err))
	}
	if manager != nil && *manager != row.EmployeeID {
		return false, domain.ErrForbidden
	}
	return row.Personal, nil
}

// CountConfirmedPersonalMessages serves the count-only history view. A concurrent
// correction of the tag does not affect the caller's right to that history.
func (s *ChatStorage) CountConfirmedPersonalMessages(ctx context.Context, companyID, chatID int64) (int, error) {
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return 0, err
	}
	const query = `
		SELECT (SELECT COUNT(*) FROM messages m WHERE m.chat_id = c.id)
		FROM chats c JOIN accounts a ON a.id = c.account_id
		WHERE a.company_id = $1 AND c.id = $2
		  AND ($3::bigint IS NULL OR a.employee_id = $3)
	`
	var count int
	if err := s.db.GetContext(ctx, &count, query, companyID, chatID, manager); err != nil {
		return 0, mapPgError(fmt.Errorf("count confirmed personal chat messages: %w", err))
	}
	return count, nil
}

// The caller holds the chat lock shared by confirmation, analysis writes and imports.
func isPersonalChatLocked(ctx context.Context, tx *sqlx.Tx, companyID, chatID int64) (bool, error) {
	var personal bool
	err := tx.GetContext(ctx, &personal, `
		SELECT EXISTS (SELECT 1 FROM confirmed_personal_chats WHERE company_id = $1 AND chat_id = $2)
	`, companyID, chatID)
	if err != nil {
		return false, mapPgError(fmt.Errorf("check confirmed personal chat: %w", err))
	}
	return personal, nil
}

func confirmPersonalChatAlerts(ctx context.Context, tx *sqlx.Tx, companyID, chatID int64) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE alerts SET resolved_at = statement_timestamp()
		WHERE company_id = $1 AND chat_id = $2 AND type <> 'personal_chat' AND resolved_at IS NULL
	`, companyID, chatID); err != nil {
		return mapPgError(fmt.Errorf("archive working alerts for personal chat: %w", err))
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO alerts (company_id, chat_id, type, created_at)
		VALUES ($1, $2, 'personal_chat', statement_timestamp())
		ON CONFLICT (chat_id, type) WHERE resolved_at IS NULL AND type <> 'custom' DO NOTHING
	`, companyID, chatID); err != nil {
		return mapPgError(fmt.Errorf("notify owner about personal chat: %w", err))
	}
	return nil
}

func archivePersonalChatAlert(ctx context.Context, tx *sqlx.Tx, companyID, chatID int64) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE alerts SET resolved_at = statement_timestamp()
		WHERE company_id = $1 AND chat_id = $2 AND type = 'personal_chat' AND resolved_at IS NULL
	`, companyID, chatID); err != nil {
		return mapPgError(fmt.Errorf("archive corrected personal chat alert: %w", err))
	}
	return nil
}
