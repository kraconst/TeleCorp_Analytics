package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

const tagColumns = "id, company_id, name, slug, color, created_at"

// The enclosing query scopes c and a to the caller's company and chat access.
// Include pending suggestions in display data. Filters still use active tags only.
const activeChatTagsJSON = `(
	SELECT COALESCE(jsonb_agg(jsonb_build_object(
		'id', t.id, 'company_id', t.company_id, 'name', t.name,
		'slug', t.slug, 'color', t.color, 'created_at', t.created_at,
		'source', ctg.source, 'state', ctg.state
	) ORDER BY t.name, t.id), '[]'::jsonb)
	FROM chat_tags ctg
	JOIN tags t ON ctg.tag_id = t.id AND t.company_id = a.company_id
	WHERE ctg.chat_id = c.id AND ctg.state IN ('active', 'suggested')
)`

func decodeChatTags(raw []byte) ([]domain.Tag, error) {
	tags := make([]domain.Tag, 0)
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &tags); err != nil {
			return nil, fmt.Errorf("decode chat tags: %w", err)
		}
	}
	return tags, nil
}

func (s *ChatStorage) ListTags(ctx context.Context, companyID int64) ([]domain.Tag, error) {
	if _, err := domain.ManagerEmployee(ctx, companyID); err != nil {
		return nil, err
	}
	tags := make([]domain.Tag, 0)
	query := `SELECT ` + tagColumns + ` FROM tags WHERE company_id = $1 ORDER BY name, id`
	if err := s.db.SelectContext(ctx, &tags, query, companyID); err != nil {
		return nil, mapPgError(fmt.Errorf("list company tags: %w", err))
	}
	return tags, nil
}

func (s *ChatStorage) CreateTag(ctx context.Context, tag domain.Tag) (*domain.Tag, error) {
	if err := requireOwnerScope(ctx, tag.CompanyID); err != nil {
		return nil, err
	}
	if !domain.ValidPersonalTagIdentity(tag.Name, tag.Slug) {
		return nil, fmt.Errorf("%w: personal chat tag name and slug must match", domain.ErrValidation)
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin create tag transaction: %w", err)
	}
	defer tx.Rollback()

	var limit int
	if err := tx.GetContext(ctx, &limit, `
		SELECT max_tags_per_company FROM companies WHERE id = $1 FOR UPDATE
	`, tag.CompanyID); err != nil {
		return nil, mapPgError(fmt.Errorf("lock company tag limit: %w", err))
	}
	var usage struct {
		Count     int  `db:"tag_count"`
		Duplicate bool `db:"duplicate"`
	}
	if err := tx.GetContext(ctx, &usage, `
		SELECT COUNT(*) AS tag_count, COUNT(*) FILTER (WHERE slug = $2) > 0 AS duplicate
		FROM tags WHERE company_id = $1
	`, tag.CompanyID, tag.Slug); err != nil {
		return nil, mapPgError(fmt.Errorf("count company tags: %w", err))
	}
	if usage.Duplicate {
		return nil, fmt.Errorf("%w: tag slug already exists", domain.ErrConflict)
	}
	if usage.Count >= limit {
		return nil, fmt.Errorf("%w: company tag limit reached", domain.ErrValidation)
	}

	color := tag.Color
	if color == "" {
		color = domain.TagColorSlate
	}
	query := `INSERT INTO tags (company_id, name, slug, color)
		VALUES ($1, $2, $3, $4) RETURNING ` + tagColumns
	var created domain.Tag
	if err := tx.GetContext(ctx, &created, query, tag.CompanyID, tag.Name, tag.Slug, color); err != nil {
		return nil, mapPgError(fmt.Errorf("insert company tag: %w", err))
	}
	if err := tx.Commit(); err != nil {
		return nil, mapPgError(fmt.Errorf("commit create tag transaction: %w", err))
	}
	return &created, nil
}

func (s *ChatStorage) UpdateTag(ctx context.Context, companyID, id int64, patch domain.TagPatch) (*domain.Tag, error) {
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return nil, err
	}
	if patch.Name == nil && patch.Color == nil {
		return nil, fmt.Errorf("%w: at least one tag field is required", domain.ErrValidation)
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tag update: %w", err)
	}
	defer tx.Rollback()
	if patch.Name != nil {
		var slug string
		if err := tx.GetContext(ctx, &slug, `
			SELECT slug FROM tags WHERE company_id = $1 AND id = $2 FOR UPDATE
		`, companyID, id); err != nil {
			return nil, mapPgError(fmt.Errorf("lock tag for rename: %w", err))
		}
		if !domain.ValidPersonalTagIdentity(*patch.Name, slug) {
			return nil, fmt.Errorf("%w: personal chat tag name and slug must match", domain.ErrValidation)
		}
	}
	query := `UPDATE tags SET name = COALESCE($3, name), color = COALESCE($4, color)
		WHERE company_id = $1 AND id = $2 RETURNING ` + tagColumns
	var updated domain.Tag
	if err := tx.GetContext(ctx, &updated, query, companyID, id, patch.Name, patch.Color); err != nil {
		return nil, mapPgError(fmt.Errorf("update company tag: %w", err))
	}
	if err := tx.Commit(); err != nil {
		return nil, mapPgError(fmt.Errorf("commit tag update: %w", err))
	}
	return &updated, nil
}

func (s *ChatStorage) DeleteTag(ctx context.Context, companyID, id int64) error {
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return err
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tag deletion: %w", err)
	}
	defer tx.Rollback()
	var slug string
	if err := tx.GetContext(ctx, &slug, `
		SELECT slug FROM tags WHERE company_id = $1 AND id = $2 FOR UPDATE
	`, companyID, id); err != nil {
		return mapPgError(fmt.Errorf("lock tag for deletion: %w", err))
	}
	if slug == domain.PersonalChatTagSlug {
		// The catalogue lock prevents concurrent confirmation while the existing
		// service alerts are archived before the associations cascade.
		if _, err := tx.ExecContext(ctx, `
			UPDATE alerts al SET resolved_at = statement_timestamp()
			FROM confirmed_personal_chats p
			WHERE al.company_id = $1 AND al.company_id = p.company_id AND al.chat_id = p.chat_id
			  AND al.type = 'personal_chat' AND al.resolved_at IS NULL
		`, companyID); err != nil {
			return mapPgError(fmt.Errorf("archive alerts before deleting personal tag: %w", err))
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tags WHERE company_id = $1 AND id = $2`, companyID, id); err != nil {
		return mapPgError(fmt.Errorf("delete company tag: %w", err))
	}
	if err := tx.Commit(); err != nil {
		return mapPgError(fmt.Errorf("commit tag deletion: %w", err))
	}
	return nil
}

// lockChatTagLimit runs after withChatAccess has locked the account. The chat
// lock serializes all assignments competing for its tag limit.
func lockChatTagLimit(ctx context.Context, tx *sqlx.Tx, companyID, chatID int64) (int, error) {
	var limit int
	if err := tx.GetContext(ctx, &limit, `
		SELECT comp.max_tags_per_chat
		FROM chats c
		JOIN accounts a ON a.id = c.account_id
		JOIN companies comp ON comp.id = a.company_id
		WHERE c.id = $1 AND comp.id = $2
		FOR UPDATE OF c FOR SHARE OF comp
	`, chatID, companyID); err != nil {
		return 0, mapPgError(fmt.Errorf("lock chat tag limit: %w", err))
	}
	return limit, nil
}

func lockTagForChatWrite(ctx context.Context, tx *sqlx.Tx, companyID, chatID, tagID int64) (int, string, error) {
	limit, err := lockChatTagLimit(ctx, tx, companyID, chatID)
	if err != nil {
		return 0, "", err
	}
	var slug string
	if err := tx.GetContext(ctx, &slug, `
		SELECT slug FROM tags WHERE company_id = $1 AND id = $2 FOR KEY SHARE
	`, companyID, tagID); err != nil {
		return 0, "", mapPgError(fmt.Errorf("lock company tag: %w", err))
	}
	return limit, slug, nil
}

func (s *ChatStorage) AttachTag(ctx context.Context, companyID, chatID, tagID int64) error {
	return withChatAccess(ctx, s.db, companyID, chatID, func(tx *sqlx.Tx) error {
		limit, slug, err := lockTagForChatWrite(ctx, tx, companyID, chatID, tagID)
		if err != nil {
			return err
		}
		var usage struct {
			Count   int  `db:"tag_count"`
			Already bool `db:"already_active"`
		}
		if err := tx.GetContext(ctx, &usage, `
			SELECT COUNT(*) AS tag_count, COUNT(*) FILTER (WHERE t.id = $3) > 0 AS already_active
			FROM chat_tags ctg
			JOIN tags t ON t.id = ctg.tag_id AND t.company_id = $1
			WHERE ctg.chat_id = $2 AND ctg.state = 'active'
		`, companyID, chatID, tagID); err != nil {
			return mapPgError(fmt.Errorf("count active chat tags: %w", err))
		}
		if !usage.Already && usage.Count >= limit {
			return fmt.Errorf("%w: chat tag limit reached", domain.ErrValidation)
		}
		result, err := tx.ExecContext(ctx, `
			INSERT INTO chat_tags (chat_id, tag_id, source, state)
			VALUES ($1, $2, 'manual', 'active')
			ON CONFLICT (chat_id, tag_id) DO UPDATE SET source = 'manual', state = 'active'
			WHERE chat_tags.source <> 'manual' OR chat_tags.state <> 'active'
		`, chatID, tagID)
		if err != nil {
			return mapPgError(fmt.Errorf("attach company tag to chat: %w", err))
		}
		if slug == domain.PersonalChatTagSlug {
			changed, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("check personal tag transition: %w", err)
			}
			if changed != 0 {
				return confirmPersonalChatAlerts(ctx, tx, companyID, chatID)
			}
		}
		return nil
	})
}

func (s *ChatStorage) DetachTag(ctx context.Context, companyID, chatID, tagID int64) error {
	return withChatAccess(ctx, s.db, companyID, chatID, func(tx *sqlx.Tx) error {
		_, slug, err := lockTagForChatWrite(ctx, tx, companyID, chatID, tagID)
		if err != nil {
			return err
		}
		if slug == domain.PersonalChatTagSlug {
			if _, err := tx.ExecContext(ctx, `
				UPDATE chat_tags SET state = 'muted'
				WHERE chat_id = $1 AND tag_id = $2 AND state IN ('active', 'suggested')
			`, chatID, tagID); err != nil {
				return mapPgError(fmt.Errorf("detach personal tag from chat: %w", err))
			}
			return archivePersonalChatAlert(ctx, tx, companyID, chatID)
		}
		// A manual removal records a suppression for a pre-existing automatic tag.
		if _, err := tx.ExecContext(ctx, `
			WITH removed AS (
				DELETE FROM chat_tags WHERE chat_id = $1 AND tag_id = $2 AND source = 'manual'
			)
			UPDATE chat_tags SET state = 'muted'
			WHERE chat_id = $1 AND tag_id = $2 AND source = 'auto' AND state IN ('active', 'suggested')
		`, chatID, tagID); err != nil {
			return mapPgError(fmt.Errorf("detach company tag from chat: %w", err))
		}
		return nil
	})
}

func (s *ChatStorage) ListChatTags(ctx context.Context, companyID, chatID int64) ([]domain.Tag, error) {
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	query := `SELECT a.employee_id,
		CASE WHEN $3::bigint IS NULL OR $3 = a.employee_id THEN ` + activeChatTagsJSON + ` END AS tags_json
		FROM chats c JOIN accounts a ON a.id = c.account_id
		WHERE a.company_id = $1 AND c.id = $2`
	var row struct {
		EmployeeID int64  `db:"employee_id"`
		Tags       []byte `db:"tags_json"`
	}
	if err := s.db.GetContext(ctx, &row, query, companyID, chatID, manager); err != nil {
		return nil, mapPgError(fmt.Errorf("list tags for chat: %w", err))
	}
	if manager != nil && *manager != row.EmployeeID {
		return nil, domain.ErrForbidden
	}
	return decodeChatTags(row.Tags)
}
