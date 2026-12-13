package usecase_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

func TestEmployeeDeactivateRejectsInvalidTransfers(t *testing.T) {
	deactivate := usecase.NewEmployeeUsecase(&mockEmployeeRepoStub{
		deactivate: func(context.Context, int64, int64, []domain.AccountTransfer) error {
			t.Fatal("invalid transfer reached the repository")
			return nil
		},
	})
	for _, test := range []struct {
		name      string
		transfers []domain.AccountTransfer
	}{
		{"invalid account", []domain.AccountTransfer{{AccountID: 0, EmployeeID: 20}}},
		{"invalid destination", []domain.AccountTransfer{{AccountID: 12, EmployeeID: -1}}},
		{"source as destination", []domain.AccountTransfer{{AccountID: 12, EmployeeID: 10}}},
		{"duplicate account", []domain.AccountTransfer{{AccountID: 12, EmployeeID: 20}, {AccountID: 12, EmployeeID: 21}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := deactivate.Deactivate(context.Background(), 1, 10, test.transfers); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("expected validation error, got %v", err)
			}
		})
	}
}

func TestEmployeeDeactivateRequiresCompanyOwner(t *testing.T) {
	deactivate := usecase.NewEmployeeUsecase(&mockEmployeeRepoStub{
		deactivate: func(context.Context, int64, int64, []domain.AccountTransfer) error {
			t.Fatal("unauthorized request reached the repository")
			return nil
		},
	})
	for _, claims := range []domain.AuthClaims{
		{CompanyID: 1, Role: domain.RoleManager},
		{CompanyID: 2, Role: domain.RoleOwner},
	} {
		ctx := domain.WithAuthClaims(context.Background(), claims)
		if err := deactivate.Deactivate(ctx, 1, 10, nil); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected forbidden for %+v, got %v", claims, err)
		}
	}
}

func TestEmployeeDeactivatePassesScopedTransferPlan(t *testing.T) {
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{CompanyID: 7, Role: domain.RoleOwner})
	transfers := []domain.AccountTransfer{{AccountID: 12, EmployeeID: 20}, {AccountID: 13, EmployeeID: 21}}
	for _, repoErr := range []error{nil, domain.ErrNotFound, domain.ErrConflict} {
		calls := 0
		deactivate := usecase.NewEmployeeUsecase(&mockEmployeeRepoStub{
			deactivate: func(_ context.Context, companyID, id int64, plan []domain.AccountTransfer) error {
				calls++
				if companyID != 7 || id != 10 || !slices.Equal(plan, transfers) {
					t.Fatalf("unexpected deactivation: company=%d employee=%d plan=%+v", companyID, id, plan)
				}
				return repoErr
			},
		})
		if err := deactivate.Deactivate(ctx, 7, 10, transfers); !errors.Is(err, repoErr) {
			t.Fatalf("expected %v, got %v", repoErr, err)
		}
		if calls != 1 {
			t.Fatalf("expected one atomic repository call, got %d", calls)
		}
	}
}
