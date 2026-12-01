package usecase_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

func TestAccountUsecase_GetDetails(t *testing.T) {
	ctx := context.Background()
	accountRepo := &mockAccountRepoStub{
		getByID: func(ctx context.Context, id int64) (*domain.Account, error) {
			if id == 1 {
				return &domain.Account{ID: 1, CompanyID: 1, EmployeeID: 10, Phone: "+79990001122"}, nil
			}
			return &domain.Account{ID: id, CompanyID: 2, EmployeeID: 20}, nil
		},
	}

	t.Run("omits metrics when stats repo is not configured", func(t *testing.T) {
		uc := usecase.NewAccountUsecase(accountRepo, nil)
		details, err := uc.GetDetails(ctx, 1, 1, time.Time{}, time.Time{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if details.Metrics != nil {
			t.Fatalf("expected nil metrics, got %+v", details.Metrics)
		}
		raw, err := json.Marshal(details)
		if err != nil {
			t.Fatalf("marshal details: %v", err)
		}
		if strings.Contains(string(raw), `"metrics"`) {
			t.Fatalf("expected metrics key to be omitted, got %s", raw)
		}
	})

	t.Run("populates metrics when stats repo is configured", func(t *testing.T) {
		statsRepo := &mockAccountDailyStatsRepo{
			getByAccountAndDateRangeFunc: func(ctx context.Context, companyID, accountID int64, from, to time.Time) ([]domain.AccountDailyStats, error) {
				return []domain.AccountDailyStats{
					{
						AccountID:       accountID,
						MessagesIn:      12,
						MessagesOut:     6,
						ActiveChats:     4,
						NewContacts:     2,
						AvgResponseTime: 30 * time.Second,
					},
				}, nil
			},
		}
		uc := usecase.NewAccountUsecase(accountRepo, nil)
		uc.SetStatsRepository(statsRepo)

		details, err := uc.GetDetails(ctx, 1, 1, time.Time{}, time.Time{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if details.Metrics == nil || details.Metrics.MessagesIn != 12 || details.Metrics.AvgResponseTime != 30*time.Second {
			t.Fatalf("unexpected metrics: %+v", details.Metrics)
		}
	})

	t.Run("enforces company isolation", func(t *testing.T) {
		uc := usecase.NewAccountUsecase(accountRepo, nil)
		_, err := uc.GetDetails(ctx, 1, 2, time.Time{}, time.Time{})
		if !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})
}
