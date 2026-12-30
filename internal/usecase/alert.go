package usecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

type AlertUsecase struct {
	alerts   AlertRepository
	rules    AlertRuleRepository
	chats    ChatRepository
	accounts AccountRepository
}

func NewAlertUsecase(alerts AlertRepository, chats ChatRepository, accounts AccountRepository) *AlertUsecase {
	rules, _ := alerts.(AlertRuleRepository)
	if isNilDependency(rules) {
		rules = nil
	}
	return &AlertUsecase{
		alerts:   alerts,
		rules:    rules,
		chats:    chats,
		accounts: accounts,
	}
}

func isValidAlertType(t domain.AlertType) bool {
	switch t {
	case domain.AlertTypeNoReply, domain.AlertTypeComplaint, domain.AlertTypeRefusal,
		domain.AlertTypeNegative, domain.AlertTypeUrgent:
		return true
	default:
		return false
	}
}

func isValidAIAlertType(t domain.AlertType) bool {
	switch t {
	case domain.AlertTypeComplaint, domain.AlertTypeRefusal,
		domain.AlertTypeNegative, domain.AlertTypeUrgent:
		return true
	default:
		return false
	}
}

func isValidAlertResolvedFilter(f domain.AlertResolvedFilter) bool {
	switch f {
	case domain.AlertResolvedFalse, domain.AlertResolvedTrue, domain.AlertResolvedAll:
		return true
	default:
		return false
	}
}

// Create вызывается обработчиками событий, когда в диалоге обнаружена проблема.
func (u *AlertUsecase) Create(ctx context.Context, alert domain.Alert) (int64, error) {
	return u.createAlert(ctx, alert, true)
}

func (u *AlertUsecase) createAlert(ctx context.Context, alert domain.Alert, verifyOwnership bool) (int64, error) {
	if alert.CompanyID <= 0 || alert.ChatID <= 0 {
		return 0, fmt.Errorf("%w: company_id and chat_id must be positive", domain.ErrValidation)
	}
	if !isValidAlertType(alert.Type) {
		return 0, fmt.Errorf("%w: invalid alert type", domain.ErrValidation)
	}
	if alert.ResolvedAt != nil {
		return 0, fmt.Errorf("%w: a new alert must be unresolved", domain.ErrValidation)
	}
	if alert.CreatedAt.IsZero() {
		alert.CreatedAt = time.Now().UTC()
	}

	if verifyOwnership {
		if _, err := chatForCompany(ctx, u.chats, u.accounts, alert.CompanyID, alert.ChatID); err != nil {
			return 0, err
		}
		if err := requireWorkingChat(ctx, u.chats, alert.CompanyID, alert.ChatID); err != nil {
			if errors.Is(err, errConfirmedPersonalChat) {
				return 0, nil
			}
			return 0, err
		}
	}
	if isNilDependency(u.alerts) {
		return 0, errors.New("alert repository is not configured")
	}

	exists, err := u.alerts.ExistsActive(ctx, alert.CompanyID, alert.ChatID, alert.Type)
	if err != nil {
		return 0, fmt.Errorf("usecase check active alert: %w", err)
	}
	if exists {
		return 0, nil
	}

	id, err := u.alerts.Create(ctx, alert)
	if err != nil {
		if errors.Is(err, domain.ErrConflict) {
			return 0, nil
		}
		return 0, fmt.Errorf("usecase create alert: %w", err)
	}
	return id, nil
}

// ApplyAIAnalysis updates automatic status, creates deduplicated alerts,
// and closes an obsolete client wait only for a verified message snapshot.
func (u *AlertUsecase) ApplyAIAnalysis(ctx context.Context, companyID, chatID int64, result *AIAnalysisResult) error {
	if companyID <= 0 {
		return fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if chatID <= 0 {
		return fmt.Errorf("%w: invalid chat_id", domain.ErrValidation)
	}
	if result == nil {
		return fmt.Errorf("%w: analysis result is required", domain.ErrValidation)
	}
	if result.SuggestedStatus != nil && !isValidChatStatus(*result.SuggestedStatus) {
		return fmt.Errorf("%w: invalid suggested chat status '%s'", domain.ErrValidation, *result.SuggestedStatus)
	}
	for _, alertType := range result.AlertTypes {
		if !isValidAIAlertType(alertType) {
			return fmt.Errorf("%w: invalid AI alert type '%s'", domain.ErrValidation, alertType)
		}
	}
	if _, err := chatForCompany(ctx, u.chats, u.accounts, companyID, chatID); err != nil {
		return err
	}
	if err := requireWorkingChat(ctx, u.chats, companyID, chatID); err != nil {
		if errors.Is(err, errConfirmedPersonalChat) {
			return nil
		}
		return err
	}
	closeReplyWait := result.ClientReplyState == ClientReplyClosed && result.AnalyzedMessageID > 0
	if (len(result.AlertTypes) > 0 || closeReplyWait) && isNilDependency(u.alerts) {
		return errors.New("alert repository is not configured")
	}

	var errs []error
	if closeReplyWait {
		if err := u.alerts.CloseClientReplyWait(ctx, companyID, chatID, result.AnalyzedMessageID); err != nil {
			errs = append(errs, fmt.Errorf("usecase close client reply wait: %w", err))
		}
	}
	if result.SuggestedStatus != nil {
		var err error
		if repo, ok := u.chats.(messageAutoStatusRepository); ok && result.AnalyzedMessageID > 0 {
			err = repo.UpdateAutoStatusForMessage(ctx, companyID, chatID, result.AnalyzedMessageID, *result.SuggestedStatus)
		} else {
			err = u.chats.UpdateAutoStatus(ctx, companyID, chatID, *result.SuggestedStatus)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("usecase apply auto status: %w", err))
		}
	}

	if len(result.AlertTypes) > 0 {
		now := time.Now().UTC()
		seen := make(map[domain.AlertType]struct{}, len(result.AlertTypes))
		for _, alertType := range result.AlertTypes {
			if _, ok := seen[alertType]; ok {
				continue
			}
			seen[alertType] = struct{}{}
			if _, err := u.createAlert(ctx, domain.Alert{
				CompanyID: companyID,
				ChatID:    chatID,
				Type:      alertType,
				CreatedAt: now,
			}, false); err != nil {
				errs = append(errs, fmt.Errorf("alert type %s: %w", alertType, err))
			}
		}
	}
	if len(result.CustomMatches) > 0 {
		if err := u.applyCustomAlertMatches(ctx, companyID, chatID, result.CustomMatches); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// CheckNoReplyAlerts находит диалоги, превысившие порог ожидания ответа компании,
// и создаёт для них алерты типа no_reply без дублирования активных сигналов.
func (u *AlertUsecase) CheckNoReplyAlerts(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if _, authenticated := domain.AuthClaimsFrom(ctx); authenticated {
		return 0, domain.ErrForbidden
	}
	if isNilDependency(u.alerts) {
		return 0, errors.New("alert repository is not configured")
	}

	candidates, err := u.alerts.FindExpiredNoReplyChats(ctx)
	if err != nil {
		return 0, fmt.Errorf("usecase find expired no_reply chats: %w", err)
	}

	now := time.Now().UTC()
	created := 0
	var errs []error
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return created, err
		}
		if c.CompanyID <= 0 || c.ChatID <= 0 {
			errs = append(errs, fmt.Errorf("chat %d (company %d): %w: invalid no_reply candidate", c.ChatID, c.CompanyID, domain.ErrValidation))
			continue
		}
		id, err := u.alerts.CreateExpiredNoReply(ctx, c.CompanyID, c.ChatID, now)
		if errors.Is(err, domain.ErrConflict) {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("chat %d (company %d): %w", c.ChatID, c.CompanyID, err))
			continue
		}
		if id > 0 {
			created++
		}
	}
	if len(errs) > 0 {
		return created, errors.Join(errs...)
	}
	return created, nil
}

func (u *AlertUsecase) ListActiveByCompany(ctx context.Context, companyID int64) ([]domain.Alert, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company_id must be positive", domain.ErrValidation)
	}
	if _, err := domain.ManagerEmployee(ctx, companyID); err != nil {
		return nil, err
	}
	if isNilDependency(u.alerts) {
		return nil, errors.New("alert repository is not configured")
	}
	alerts, err := u.alerts.ListActiveByCompany(ctx, companyID)
	if err != nil {
		return nil, fmt.Errorf("usecase list active alerts: %w", err)
	}
	if alerts == nil {
		alerts = make([]domain.Alert, 0)
	}
	return alerts, nil
}

func (u *AlertUsecase) ListByCompany(ctx context.Context, companyID int64, filter domain.AlertFilter) ([]domain.Alert, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company_id must be positive", domain.ErrValidation)
	}
	if filter.Resolved == "" {
		filter.Resolved = domain.AlertResolvedFalse
	} else if !isValidAlertResolvedFilter(filter.Resolved) {
		return nil, fmt.Errorf("%w: invalid resolved filter '%s'", domain.ErrValidation, filter.Resolved)
	}
	if filter.Type != nil && *filter.Type != domain.AlertTypeCustom && *filter.Type != domain.AlertTypePersonalChat && !isValidAlertType(*filter.Type) {
		return nil, fmt.Errorf("%w: invalid alert type '%s'", domain.ErrValidation, *filter.Type)
	}
	if filter.RuleID != nil && *filter.RuleID <= 0 {
		return nil, fmt.Errorf("%w: invalid rule_id", domain.ErrValidation)
	}
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if manager != nil && filter.Type != nil && *filter.Type == domain.AlertTypePersonalChat {
		return nil, domain.ErrForbidden
	}
	if isNilDependency(u.alerts) {
		return nil, errors.New("alert repository is not configured")
	}
	alerts, err := u.alerts.ListByCompany(ctx, companyID, filter)
	if err != nil {
		return nil, fmt.Errorf("usecase list alerts: %w", err)
	}
	if alerts == nil {
		alerts = make([]domain.Alert, 0)
	}
	return alerts, nil
}

// Resolve сохраняет время первого закрытия; повторный вызов безопасен.
func (u *AlertUsecase) Resolve(ctx context.Context, companyID, id int64) error {
	if companyID <= 0 || id <= 0 {
		return fmt.Errorf("%w: company_id and id must be positive", domain.ErrValidation)
	}
	if _, err := domain.ManagerEmployee(ctx, companyID); err != nil {
		return err
	}
	if isNilDependency(u.alerts) {
		return errors.New("alert repository is not configured")
	}
	if err := u.alerts.Resolve(ctx, companyID, id); err != nil {
		return fmt.Errorf("usecase resolve alert: %w", err)
	}
	return nil
}
