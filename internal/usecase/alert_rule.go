package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

var errAlertRuleRepositoryUnavailable = errors.New("alert rule repository is not configured")

func requireAlertRuleOwner(ctx context.Context, companyID int64) error {
	if companyID <= 0 {
		return fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	return requireOwner(ctx, companyID)
}

func (u *AlertUsecase) ListAlertRules(ctx context.Context, companyID int64) ([]domain.AlertRule, error) {
	if err := requireAlertRuleOwner(ctx, companyID); err != nil {
		return nil, err
	}
	if u.rules == nil {
		return nil, errAlertRuleRepositoryUnavailable
	}
	rules, err := u.rules.ListAlertRules(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if rules == nil {
		rules = []domain.AlertRule{}
	}
	return rules, nil
}

func (u *AlertUsecase) CreateAlertRule(ctx context.Context, rule domain.AlertRule) (*domain.AlertRule, error) {
	if err := requireAlertRuleOwner(ctx, rule.CompanyID); err != nil {
		return nil, err
	}
	name, err := normalizeAlertRuleField(rule.Name, "name", 1, 80)
	if err != nil {
		return nil, err
	}
	condition, err := normalizeAlertRuleField(rule.Condition, "condition", 5, 500)
	if err != nil {
		return nil, err
	}
	if u.rules == nil {
		return nil, errAlertRuleRepositoryUnavailable
	}
	return u.rules.CreateAlertRule(ctx, domain.AlertRule{
		CompanyID: rule.CompanyID,
		Name:      name,
		Condition: condition,
		IsActive:  rule.IsActive,
	})
}

func (u *AlertUsecase) UpdateAlertRule(ctx context.Context, companyID, id int64, patch domain.AlertRulePatch) (*domain.AlertRule, error) {
	if err := requireAlertRuleOwner(ctx, companyID); err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, fmt.Errorf("%w: invalid rule_id", domain.ErrValidation)
	}
	if patch.Name == nil && patch.Condition == nil && patch.IsActive == nil {
		return nil, fmt.Errorf("%w: at least one rule field must be provided", domain.ErrValidation)
	}
	if patch.Name != nil {
		name, err := normalizeAlertRuleField(*patch.Name, "name", 1, 80)
		if err != nil {
			return nil, err
		}
		patch.Name = &name
	}
	if patch.Condition != nil {
		condition, err := normalizeAlertRuleField(*patch.Condition, "condition", 5, 500)
		if err != nil {
			return nil, err
		}
		patch.Condition = &condition
	}
	if u.rules == nil {
		return nil, errAlertRuleRepositoryUnavailable
	}
	return u.rules.UpdateAlertRule(ctx, companyID, id, patch)
}

func (u *AlertUsecase) DeleteAlertRule(ctx context.Context, companyID, id int64) error {
	if err := requireAlertRuleOwner(ctx, companyID); err != nil {
		return err
	}
	if id <= 0 {
		return fmt.Errorf("%w: invalid rule_id", domain.ErrValidation)
	}
	if u.rules == nil {
		return errAlertRuleRepositoryUnavailable
	}
	return u.rules.DeleteAlertRule(ctx, companyID, id)
}

func normalizeAlertRuleField(raw, field string, minLength, maxLength int) (string, error) {
	value := strings.TrimSpace(raw)
	length := utf8.RuneCountInString(value)
	if length < minLength || length > maxLength || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
		return "", fmt.Errorf("%w: %s must contain between %d and %d characters", domain.ErrValidation, field, minLength, maxLength)
	}
	return value, nil
}

func (u *AlertUsecase) applyCustomAlertMatches(ctx context.Context, companyID, chatID int64, matches []domain.CustomAlertMatch) error {
	if u.rules == nil {
		return errAlertRuleRepositoryUnavailable
	}
	var errs []error
	seen := make(map[int64]struct{}, len(matches))
	for _, match := range matches {
		if match.RuleID <= 0 || match.RuleRevision <= 0 || match.MessageID <= 0 {
			errs = append(errs, fmt.Errorf("%w: invalid custom alert match", domain.ErrValidation))
			continue
		}
		if _, exists := seen[match.RuleID]; exists {
			continue
		}
		seen[match.RuleID] = struct{}{}
		if _, err := u.rules.CreateCustomAlert(ctx, companyID, chatID, match); err != nil {
			errs = append(errs, fmt.Errorf("custom alert rule %d: %w", match.RuleID, err))
		}
	}
	return errors.Join(errs...)
}
