package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

const alertRuleColumns = "id, company_id, name, condition, is_active, revision, created_at, updated_at"

func (s *AlertStorage) ListAlertRules(ctx context.Context, companyID int64) ([]domain.AlertRule, error) {
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return nil, err
	}
	rules := make([]domain.AlertRule, 0)
	query := `SELECT ` + alertRuleColumns + ` FROM alert_rules WHERE company_id = $1 ORDER BY lower(name), id`
	if err := s.db.SelectContext(ctx, &rules, query, companyID); err != nil {
		return nil, mapPgError(fmt.Errorf("list alert rules: %w", err))
	}
	return rules, nil
}

// ListActiveAlertRules is used by the existing, company-scoped summary workflow.
func (s *ChatSummaryStorage) ListActiveAlertRules(ctx context.Context, companyID int64) ([]domain.AlertRule, error) {
	if _, err := domain.ManagerEmployee(ctx, companyID); err != nil {
		return nil, err
	}
	rules := make([]domain.AlertRule, 0)
	query := `SELECT ` + alertRuleColumns + ` FROM alert_rules WHERE company_id = $1 AND is_active ORDER BY id`
	if err := s.db.SelectContext(ctx, &rules, query, companyID); err != nil {
		return nil, mapPgError(fmt.Errorf("list active alert rules for summary: %w", err))
	}
	return rules, nil
}

func (s *AlertStorage) CreateAlertRule(ctx context.Context, rule domain.AlertRule) (*domain.AlertRule, error) {
	var created domain.AlertRule
	err := s.withAlertRuleCompanyLock(ctx, rule.CompanyID, func(tx *sqlx.Tx) error {
		if err := checkAlertRuleCapacity(ctx, tx, rule.CompanyID, 0, rule.Name, rule.IsActive); err != nil {
			return err
		}
		query := `INSERT INTO alert_rules (company_id, name, condition, is_active)
			VALUES ($1, $2, $3, $4) RETURNING ` + alertRuleColumns
		if err := tx.GetContext(ctx, &created, query, rule.CompanyID, rule.Name, rule.Condition, rule.IsActive); err != nil {
			return mapPgError(fmt.Errorf("insert alert rule: %w", err))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}

func (s *AlertStorage) UpdateAlertRule(ctx context.Context, companyID, id int64, patch domain.AlertRulePatch) (*domain.AlertRule, error) {
	var updated domain.AlertRule
	err := s.withAlertRuleCompanyLock(ctx, companyID, func(tx *sqlx.Tx) error {
		if patch.Name == nil && patch.Condition == nil && patch.IsActive == nil {
			return fmt.Errorf("%w: at least one alert rule field is required", domain.ErrValidation)
		}
		var current domain.AlertRule
		query := `SELECT ` + alertRuleColumns + ` FROM alert_rules WHERE company_id = $1 AND id = $2 FOR UPDATE`
		if err := tx.GetContext(ctx, &current, query, companyID, id); err != nil {
			return mapPgError(fmt.Errorf("lock alert rule: %w", err))
		}
		if patch.Name != nil {
			current.Name = *patch.Name
		}
		if patch.Condition != nil {
			current.Condition = *patch.Condition
		}
		enabling := patch.IsActive != nil && *patch.IsActive && !current.IsActive
		if patch.IsActive != nil {
			current.IsActive = *patch.IsActive
		}
		if err := checkAlertRuleCapacity(ctx, tx, companyID, id, current.Name, enabling); err != nil {
			return err
		}
		query = `UPDATE alert_rules SET name = $3, condition = $4, is_active = $5,
			revision = revision + 1, updated_at = statement_timestamp()
			WHERE company_id = $1 AND id = $2 RETURNING ` + alertRuleColumns
		if err := tx.GetContext(ctx, &updated, query, companyID, id, current.Name, current.Condition, current.IsActive); err != nil {
			return mapPgError(fmt.Errorf("update alert rule: %w", err))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func (s *AlertStorage) DeleteAlertRule(ctx context.Context, companyID, id int64) error {
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return err
	}
	var deletedID int64
	if err := s.db.GetContext(ctx, &deletedID, `
		DELETE FROM alert_rules WHERE company_id = $1 AND id = $2 RETURNING id
	`, companyID, id); err != nil {
		return mapPgError(fmt.Errorf("delete alert rule: %w", err))
	}
	return nil
}

// Serializes changes to the active-rule count within one company.
func (s *AlertStorage) withAlertRuleCompanyLock(ctx context.Context, companyID int64, change func(*sqlx.Tx) error) error {
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return err
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin alert rule transaction: %w", err)
	}
	defer tx.Rollback()
	var lockedID int64
	if err := tx.GetContext(ctx, &lockedID, `SELECT id FROM companies WHERE id = $1 FOR NO KEY UPDATE`, companyID); err != nil {
		return mapPgError(fmt.Errorf("lock company for alert rules: %w", err))
	}
	if err := change(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return mapPgError(fmt.Errorf("commit alert rule transaction: %w", err))
	}
	return nil
}

func checkAlertRuleCapacity(ctx context.Context, tx *sqlx.Tx, companyID, exceptID int64, name string, addingActive bool) error {
	var usage struct {
		Active    int  `db:"active_count"`
		Duplicate bool `db:"duplicate"`
	}
	const query = `SELECT COUNT(*) FILTER (WHERE is_active) AS active_count,
		COUNT(*) FILTER (WHERE lower(name) = lower($3)) > 0 AS duplicate
		FROM alert_rules WHERE company_id = $1 AND id <> $2`
	if err := tx.GetContext(ctx, &usage, query, companyID, exceptID, name); err != nil {
		return mapPgError(fmt.Errorf("check alert rule capacity: %w", err))
	}
	if usage.Duplicate {
		return fmt.Errorf("%w: alert rule name already exists", domain.ErrConflict)
	}
	if addingActive && usage.Active >= domain.MaxActiveAlertRules {
		return fmt.Errorf("%w: active alert rule limit reached", domain.ErrValidation)
	}
	return nil
}

func (s *AlertStorage) CreateCustomAlert(ctx context.Context, companyID, chatID int64, match domain.CustomAlertMatch) (int64, error) {
	var id int64
	err := withChatAccess(ctx, s.db, companyID, chatID, func(tx *sqlx.Tx) error {
		if err := lockAlertChat(ctx, tx, chatID); err != nil {
			return err
		}
		// Hold the rule stable until the insert commits. Re-evaluation and edits
		// may race after the provider began reading the earlier revision.
		var lockedRuleID int64
		const lockRule = `SELECT id FROM alert_rules
			WHERE company_id = $1 AND id = $2 AND is_active AND revision = $3
			FOR SHARE`
		if err := tx.GetContext(ctx, &lockedRuleID, lockRule, companyID, match.RuleID, match.RuleRevision); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return mapPgError(fmt.Errorf("lock matching alert rule: %w", err))
		}
		const query = `INSERT INTO alerts (
			company_id, chat_id, type, rule_id, rule_name_snapshot, rule_condition_snapshot, custom_event_message_id
		)
		SELECT r.company_id, m.chat_id, 'custom', r.id, r.name, r.condition, m.id
		FROM alert_rules r
		JOIN messages m ON m.id = $4 AND m.chat_id = $2
		WHERE r.company_id = $1 AND r.id = $3
		  AND NOT EXISTS (
			SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = r.company_id AND p.chat_id = m.chat_id
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM alerts prior
			WHERE prior.company_id = r.company_id AND prior.chat_id = m.chat_id
			  AND prior.rule_id = r.id AND prior.type = 'custom'
			  AND prior.resolved_at >= m.sent_at
		  )
		ON CONFLICT DO NOTHING RETURNING id`
		if err := tx.GetContext(ctx, &id, query, companyID, chatID, lockedRuleID, match.MessageID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return mapPgError(fmt.Errorf("insert custom alert: %w", err))
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}
