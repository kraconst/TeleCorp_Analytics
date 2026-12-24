package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

// ListAutoTagCandidates returns only unassigned tags from the chat's company catalogue.
func (s *ChatStorage) ListAutoTagCandidates(ctx context.Context, companyID, chatID int64) ([]domain.Tag, error) {
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	const query = `
		SELECT a.employee_id,
			CASE WHEN $3::bigint IS NULL OR a.employee_id = $3 THEN (
				SELECT COALESCE(jsonb_agg(jsonb_build_object(
					'id', t.id, 'company_id', t.company_id, 'name', t.name,
					'slug', t.slug, 'color', t.color, 'created_at', t.created_at
				) ORDER BY t.id), '[]'::jsonb)
				FROM tags t
				WHERE t.company_id = a.company_id AND NOT EXISTS (
					SELECT 1 FROM chat_tags ctg WHERE ctg.chat_id = c.id AND ctg.tag_id = t.id
				)
			) END AS tags_json
		FROM chats c JOIN accounts a ON a.id = c.account_id
		WHERE a.company_id = $1 AND c.id = $2`
	var row struct {
		EmployeeID int64  `db:"employee_id"`
		Tags       []byte `db:"tags_json"`
	}
	if err := s.db.GetContext(ctx, &row, query, companyID, chatID, manager); err != nil {
		return nil, mapPgError(fmt.Errorf("list automatic tag candidates: %w", err))
	}
	if manager != nil && *manager != row.EmployeeID {
		return nil, domain.ErrForbidden
	}
	return decodeChatTags(row.Tags)
}

// ApplyAutoTags checks the analyzed message and the offered catalogue snapshot
// under the chat lock, without replacing any existing assignment or suppression.
func (s *ChatStorage) ApplyAutoTags(ctx context.Context, companyID, chatID, analyzedMessageID int64, candidates []domain.Tag) error {
	return withChatAccess(ctx, s.db, companyID, chatID, func(tx *sqlx.Tx) error {
		if len(candidates) == 0 {
			return nil
		}
		limit, err := lockChatTagLimit(ctx, tx, companyID, chatID)
		if err != nil {
			return err
		}
		personal, err := isPersonalChatLocked(ctx, tx, companyID, chatID)
		if err != nil || personal {
			return err
		}
		var isFresh bool
		if err := tx.GetContext(ctx, &isFresh, `
			SELECT COALESCE((
				SELECT m.id = $2 FROM messages m WHERE m.chat_id = $1
				ORDER BY m.sent_at DESC, m.telegram_message_id DESC LIMIT 1
			), false)
		`, chatID, analyzedMessageID); err != nil {
			return mapPgError(fmt.Errorf("check automatic tag message freshness: %w", err))
		}
		if !isFresh {
			return nil
		}
		var active int
		if err := tx.GetContext(ctx, &active, `
			SELECT COUNT(*) FROM chat_tags ctg
			JOIN tags t ON t.id = ctg.tag_id AND t.company_id = $1
			WHERE ctg.chat_id = $2 AND ctg.state = 'active'
		`, companyID, chatID); err != nil {
			return mapPgError(fmt.Errorf("count active tags before automatic assignment: %w", err))
		}
		for _, candidate := range candidates {
			if candidate.CompanyID != companyID {
				continue
			}
			if candidate.Slug != domain.PersonalChatTagSlug && active >= limit {
				continue
			}
			const query = `
				INSERT INTO chat_tags (chat_id, tag_id, source, state)
				SELECT $2, t.id, 'auto', CASE WHEN t.slug = $6 THEN 'suggested' ELSE 'active' END
				FROM tags t
				WHERE t.company_id = $1 AND t.id = $3 AND t.name = $4 AND t.slug = $5
				FOR SHARE OF t
				ON CONFLICT (chat_id, tag_id) DO NOTHING
				RETURNING state`
			var state domain.TagState
			err := tx.GetContext(ctx, &state, query, companyID, chatID, candidate.ID, candidate.Name, candidate.Slug, domain.PersonalChatTagSlug)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return mapPgError(fmt.Errorf("apply automatic chat tag: %w", err))
			}
			if state == domain.TagStateActive {
				active++
			}
		}
		return nil
	})
}
