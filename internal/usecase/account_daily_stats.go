package usecase

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

type AccountDailyStatsUsecase struct {
	repo                AccountDailyStatsRepository
	accounts            AccountRepository
	notificationScan    chan struct{}
	notificationAfterID int64 // Protected by notificationScan.
}

func NewAccountDailyStatsUsecase(repo AccountDailyStatsRepository, accounts AccountRepository) *AccountDailyStatsUsecase {
	return &AccountDailyStatsUsecase{
		repo:             repo,
		accounts:         accounts,
		notificationScan: make(chan struct{}, 1),
	}
}

func (u *AccountDailyStatsUsecase) Upsert(ctx context.Context, stats domain.AccountDailyStats) error {
	if stats.AccountID <= 0 {
		return fmt.Errorf("%w: account_id must be a positive number", domain.ErrValidation)
	}
	if stats.Day.IsZero() {
		return fmt.Errorf("%w: day is required", domain.ErrValidation)
	}
	if stats.MessagesIn < 0 || stats.MessagesOut < 0 || stats.ActiveChats < 0 || stats.NewContacts < 0 || stats.AvgResponseTime < 0 || stats.ResponseCount < 0 {
		return fmt.Errorf("%w: metric values cannot be negative", domain.ErrValidation)
	}
	if u.accounts != nil {
		if _, err := u.accounts.GetByID(ctx, stats.AccountID); err != nil {
			return err
		}
	}
	return u.repo.Upsert(ctx, stats)
}

func (u *AccountDailyStatsUsecase) IncrementCounters(ctx context.Context, accountID int64, day time.Time, messagesIn, messagesOut, newContacts int) error {
	if accountID <= 0 {
		return fmt.Errorf("%w: account_id must be a positive number", domain.ErrValidation)
	}
	if day.IsZero() {
		return fmt.Errorf("%w: day is required", domain.ErrValidation)
	}
	if messagesIn < 0 || messagesOut < 0 || newContacts < 0 {
		return fmt.Errorf("%w: increment values cannot be negative", domain.ErrValidation)
	}
	if u.accounts != nil {
		if _, err := u.accounts.GetByID(ctx, accountID); err != nil {
			return err
		}
	}
	return u.repo.IncrementCounters(ctx, accountID, day, messagesIn, messagesOut, newContacts)
}

func (u *AccountDailyStatsUsecase) GetByAccountAndDateRange(ctx context.Context, companyID, accountID int64, from, to time.Time) ([]domain.AccountDailyStats, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company_id must be a positive number", domain.ErrValidation)
	}
	if accountID <= 0 {
		return nil, fmt.Errorf("%w: account_id must be a positive number", domain.ErrValidation)
	}
	from, to, err := normalizeStatsDateRange(from, to)
	if err != nil {
		return nil, err
	}
	if !isNilDependency(u.accounts) {
		if _, err := accountForCompany(ctx, u.accounts, companyID, accountID); err != nil {
			return nil, err
		}
	}
	if isNilDependency(u.repo) {
		return nil, errors.New("account stats repository is not configured")
	}
	return u.repo.GetByAccountAndDateRange(ctx, companyID, accountID, from, to)
}

func (u *AccountDailyStatsUsecase) GetAccountMetrics(ctx context.Context, companyID, accountID int64, from, to time.Time) (*domain.AccountMetrics, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company_id must be a positive number", domain.ErrValidation)
	}
	if accountID <= 0 {
		return nil, fmt.Errorf("%w: account_id must be a positive number", domain.ErrValidation)
	}
	from, to, err := normalizeStatsDateRange(from, to)
	if err != nil {
		return nil, err
	}
	if !isNilDependency(u.accounts) {
		if _, err := accountForCompany(ctx, u.accounts, companyID, accountID); err != nil {
			return nil, err
		}
	}
	if isNilDependency(u.repo) {
		return nil, nil
	}
	return aggregateAccountMetrics(ctx, u.repo, companyID, accountID, from, to)
}

func (u *AccountDailyStatsUsecase) GetByCompanyAndDateRange(ctx context.Context, companyID int64, from, to time.Time) ([]domain.AccountDailyStats, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company_id must be a positive number", domain.ErrValidation)
	}
	from, to, err := normalizeStatsDateRange(from, to)
	if err != nil {
		return nil, err
	}
	if err := u.requireCompanyOwner(ctx, companyID); err != nil {
		return nil, err
	}
	return u.repo.GetByCompanyAndDateRange(ctx, companyID, from, to)
}

func (u *AccountDailyStatsUsecase) GetDashboard(ctx context.Context, companyID int64, from, to time.Time) (*domain.DashboardStats, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company_id must be a positive number", domain.ErrValidation)
	}
	from, to, err := normalizeStatsDateRange(from, to)
	if err != nil {
		return nil, err
	}
	if err := u.requireCompanyOwner(ctx, companyID); err != nil {
		return nil, err
	}
	return u.repo.GetDashboard(ctx, companyID, from, to)
}

func (u *AccountDailyStatsUsecase) GetAccountRatings(ctx context.Context, companyID int64, from, to time.Time) ([]domain.AccountRating, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company_id must be a positive number", domain.ErrValidation)
	}
	from, to, err := normalizeStatsDateRange(from, to)
	if err != nil {
		return nil, err
	}
	if err := u.requireCompanyOwner(ctx, companyID); err != nil {
		return nil, err
	}
	return u.repo.GetAccountRatings(ctx, companyID, from, to)
}

// DefaultStatsStart counts the end date as one of the 30 calendar dates.
func DefaultStatsStart(to time.Time) time.Time {
	return to.AddDate(0, 0, 1-30)
}

func normalizeStatsDateRange(from, to time.Time) (time.Time, time.Time, error) {
	if to.IsZero() {
		to = time.Now().UTC()
	}
	if from.IsZero() {
		from = DefaultStatsStart(to)
	}
	if from.After(to) {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: 'from' date must be before or equal to 'to' date", domain.ErrValidation)
	}
	return from, to, nil
}

func aggregateAccountMetrics(ctx context.Context, repo AccountDailyStatsRepository, companyID, accountID int64, from, to time.Time) (*domain.AccountMetrics, error) {
	rows, err := repo.GetByAccountAndDateRange(ctx, companyID, accountID, from, to)
	if err != nil {
		return nil, err
	}
	metrics := &domain.AccountMetrics{}
	var weightedSum, totalResponses, duration, weight big.Int
	for _, row := range rows {
		metrics.MessagesIn += row.MessagesIn
		metrics.MessagesOut += row.MessagesOut
		if row.ActiveChats > metrics.ActiveChats {
			metrics.ActiveChats = row.ActiveChats
		}
		metrics.NewContacts += row.NewContacts
		count := row.ResponseCount
		if count == 0 && row.AvgResponseTime > 0 {
			// A positive legacy mean establishes at least one measured reply.
			count = 1
		}
		weight.SetInt64(int64(count))
		totalResponses.Add(&totalResponses, &weight)
		duration.SetInt64(int64(row.AvgResponseTime))
		weightedSum.Add(&weightedSum, duration.Mul(&duration, &weight))
	}
	if totalResponses.Sign() > 0 {
		weightedSum.Div(&weightedSum, &totalResponses)
		metrics.AvgResponseTime = time.Duration(weightedSum.Int64())
	}
	return metrics, nil
}

func (u *AccountDailyStatsUsecase) requireCompanyOwner(ctx context.Context, companyID int64) error {
	if err := requireOwner(ctx, companyID); err != nil {
		return err
	}
	if isNilDependency(u.repo) {
		return errors.New("account stats repository is not configured")
	}
	return nil
}
