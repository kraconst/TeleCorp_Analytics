package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

type ChatSummaryStorage struct {
	db *sqlx.DB
}

func NewChatSummaryStorage(db *sqlx.DB) *ChatSummaryStorage {
	return &ChatSummaryStorage{db: db}
}

func (s *ChatSummaryStorage) Upsert(ctx context.Context, companyID int64, summary domain.ChatSummary) error {
	// The bits protect topic, agreements, next step, open questions and risk, in that order.
	// PostgreSQL compares with the locked row so a generation finishing after a manual
	// save cannot overwrite an edited field, including a deliberately cleared one.
	const query = `
		INSERT INTO chat_summaries AS stored (
			chat_id, topic, agreements, next_step, open_questions, risk, last_message_id, generated_at, manual_fields
		)
		SELECT c.id, $2, $3, $4, $5, $6::varchar, $7, $8,
			CASE WHEN $10 THEN
				CASE WHEN $2 <> '' THEN 1 ELSE 0 END
				| CASE WHEN $3 <> '' THEN 2 ELSE 0 END
				| CASE WHEN $4 <> '' THEN 4 ELSE 0 END
				| CASE WHEN $5 <> '' THEN 8 ELSE 0 END
				| CASE WHEN $6::varchar <> 'low' THEN 16 ELSE 0 END
				ELSE 0 END
		FROM chats c JOIN accounts a ON a.id = c.account_id
		WHERE c.id = $1 AND a.company_id = $9
			AND ($11::timestamptz IS NULL OR EXISTS (SELECT 1 FROM chat_summaries s WHERE s.chat_id = c.id))
		ON CONFLICT (chat_id) DO UPDATE SET
			topic = CASE WHEN $10 OR (stored.manual_fields & 1) = 0 THEN EXCLUDED.topic ELSE stored.topic END,
			agreements = CASE WHEN $10 OR (stored.manual_fields & 2) = 0 THEN EXCLUDED.agreements ELSE stored.agreements END,
			next_step = CASE WHEN $10 OR (stored.manual_fields & 4) = 0 THEN EXCLUDED.next_step ELSE stored.next_step END,
			open_questions = CASE WHEN $10 OR (stored.manual_fields & 8) = 0 THEN EXCLUDED.open_questions ELSE stored.open_questions END,
			risk = CASE WHEN $10 OR (stored.manual_fields & 16) = 0 THEN EXCLUDED.risk ELSE stored.risk END,
			last_message_id = EXCLUDED.last_message_id,
			generated_at = EXCLUDED.generated_at,
			manual_fields = CASE WHEN $10 THEN stored.manual_fields
				| CASE WHEN stored.topic IS DISTINCT FROM EXCLUDED.topic THEN 1 ELSE 0 END
				| CASE WHEN stored.agreements IS DISTINCT FROM EXCLUDED.agreements THEN 2 ELSE 0 END
				| CASE WHEN stored.next_step IS DISTINCT FROM EXCLUDED.next_step THEN 4 ELSE 0 END
				| CASE WHEN stored.open_questions IS DISTINCT FROM EXCLUDED.open_questions THEN 8 ELSE 0 END
				| CASE WHEN stored.risk IS DISTINCT FROM EXCLUDED.risk THEN 16 ELSE 0 END
				ELSE stored.manual_fields END
		-- A valid message supersedes a dangling legacy pointer, regardless of
		-- local ID. A zero marker must never displace an existing message.
		WHERE COALESCE((
			SELECT prev.id IS NULL OR (prev.sent_at, prev.telegram_message_id) <= (incoming.sent_at, incoming.telegram_message_id)
			FROM messages incoming
			LEFT JOIN messages prev ON prev.chat_id = incoming.chat_id AND prev.id = stored.last_message_id
			WHERE incoming.chat_id = stored.chat_id AND incoming.id = EXCLUDED.last_message_id
		), stored.last_message_id = 0 AND EXCLUDED.last_message_id = 0)
			AND ($11::timestamptz IS NULL OR stored.generated_at = $11)
	`
	genAt := summary.GeneratedAt
	if genAt.IsZero() {
		genAt = time.Now().UTC()
	}
	risk := summary.Risk
	if risk == "" {
		risk = domain.RiskLow
	}

	return withChatAccess(ctx, s.db, companyID, summary.ChatID, func(tx *sqlx.Tx) error {
		if err := lockAlertChat(ctx, tx, summary.ChatID); err != nil {
			return err
		}
		personal, err := isPersonalChatLocked(ctx, tx, companyID, summary.ChatID)
		if err != nil {
			return err
		}
		if personal {
			return domain.ErrForbidden
		}
		if summary.ManualEdit && summary.LastMessageID != 0 {
			var id int64
			err := tx.GetContext(ctx, &id, `SELECT id FROM messages
				WHERE chat_id = $1 AND id = $2 FOR KEY SHARE`, summary.ChatID, summary.LastMessageID)
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: invalid last_message_id", domain.ErrValidation)
			}
			if err != nil {
				return mapPgError(fmt.Errorf("validate summary message: %w", err))
			}
		}
		result, err := tx.ExecContext(ctx, query,
			summary.ChatID,
			summary.Topic,
			summary.Agreements,
			summary.NextStep,
			summary.OpenQuestions,
			risk,
			summary.LastMessageID,
			genAt,
			companyID,
			summary.ManualEdit,
			summary.BaseGeneratedAt,
		)
		if err != nil {
			return mapPgError(fmt.Errorf("upsert chat summary: %w", err))
		}
		if summary.ManualEdit {
			rows, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("check manual summary update: %w", err)
			}
			if rows == 0 {
				return fmt.Errorf("%w: chat summary changed since editing began", domain.ErrConflict)
			}
		}
		return nil
	})
}

func (s *ChatSummaryStorage) GetByChatID(ctx context.Context, companyID, chatID int64) (*domain.ChatSummary, error) {
	managerID, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	query := `
		SELECT s.chat_id, s.topic, s.agreements, s.next_step, s.open_questions, s.risk, s.last_message_id, s.generated_at
		FROM chat_summaries s
		JOIN chats c ON c.id = s.chat_id
		JOIN accounts a ON a.id = c.account_id
		WHERE s.chat_id = $1 AND a.company_id = $2
		  AND ($3::bigint IS NULL OR a.employee_id = $3)
		  AND NOT EXISTS (
		      SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = a.company_id AND p.chat_id = c.id
		  )
	`
	var summary domain.ChatSummary
	err = s.db.GetContext(ctx, &summary, query, chatID, companyID, managerID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("select chat summary by chat_id: %w", err)
	}
	return &summary, nil
}
