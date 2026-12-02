package usecase_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type companyRepoStub struct {
	created      domain.Company
	updatedID    int64
	updatedPatch domain.CompanyPatch
	updateFn     func(context.Context, int64, domain.CompanyPatch) (*domain.Company, error)
}

func (s *companyRepoStub) Create(_ context.Context, c domain.Company) (int64, error) {
	s.created = c
	return 1, nil
}

func (s *companyRepoStub) GetByID(context.Context, int64) (*domain.Company, error) {
	return nil, domain.ErrNotFound
}

func (s *companyRepoStub) Update(ctx context.Context, id int64, patch domain.CompanyPatch) (*domain.Company, error) {
	s.updatedID = id
	s.updatedPatch = patch
	if s.updateFn != nil {
		return s.updateFn(ctx, id, patch)
	}
	res := &domain.Company{ID: id}
	if patch.Name != nil {
		res.Name = *patch.Name
	}
	if patch.Timezone != nil {
		res.Timezone = *patch.Timezone
	}
	if patch.NoReplyThreshold != nil {
		res.NoReplyThreshold = *patch.NoReplyThreshold
	}
	return res, nil
}

func TestCompanyCreateRejectsLocalTimezone(t *testing.T) {
	repo := &companyRepoStub{}
	uc := usecase.NewCompanyUsecase(repo)

	for _, tz := range []string{"Local", "local", "  LOCAL  "} {
		_, err := uc.Create(t.Context(), domain.Company{
			Name:     "Acme",
			Timezone: tz,
		})
		if !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("timezone %q: expected ErrValidation, got %v", tz, err)
		}
	}

	id, err := uc.Create(t.Context(), domain.Company{
		Name:     "Acme",
		Timezone: "  Europe/Moscow  ",
	})
	if err != nil || id != 1 {
		t.Fatalf("expected valid timezone to succeed, got id=%d err=%v", id, err)
	}
	if repo.created.Timezone != "Europe/Moscow" {
		t.Fatalf("expected trimmed timezone Europe/Moscow, got %q", repo.created.Timezone)
	}
}

func strPtr(s string) *string { return &s }

func durPtr(d time.Duration) *time.Duration { return &d }

func TestCompanyUsecase_Update(t *testing.T) {
	ctx := context.Background()

	t.Run("invalid company id", func(t *testing.T) {
		uc := usecase.NewCompanyUsecase(&companyRepoStub{
			updateFn: func(context.Context, int64, domain.CompanyPatch) (*domain.Company, error) {
				t.Fatal("repo must not be called")
				return nil, nil
			},
		})
		for _, id := range []int64{0, -1} {
			_, err := uc.Update(ctx, id, domain.CompanyPatch{Name: strPtr("Acme")})
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("id=%d: expected ErrValidation, got %v", id, err)
			}
		}
	})

	t.Run("empty patch rejected", func(t *testing.T) {
		uc := usecase.NewCompanyUsecase(&companyRepoStub{
			updateFn: func(context.Context, int64, domain.CompanyPatch) (*domain.Company, error) {
				t.Fatal("repo must not be called")
				return nil, nil
			},
		})
		_, err := uc.Update(ctx, 1, domain.CompanyPatch{})
		if !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("expected ErrValidation, got %v", err)
		}
	})

	t.Run("invalid name rejected", func(t *testing.T) {
		uc := usecase.NewCompanyUsecase(&companyRepoStub{
			updateFn: func(context.Context, int64, domain.CompanyPatch) (*domain.Company, error) {
				t.Fatal("repo must not be called")
				return nil, nil
			},
		})
		for _, name := range []string{"", "   ", strings.Repeat("а", 256)} {
			_, err := uc.Update(ctx, 1, domain.CompanyPatch{Name: strPtr(name)})
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("name len=%d: expected ErrValidation, got %v", len(name), err)
			}
		}
	})

	t.Run("invalid timezone rejected", func(t *testing.T) {
		uc := usecase.NewCompanyUsecase(&companyRepoStub{
			updateFn: func(context.Context, int64, domain.CompanyPatch) (*domain.Company, error) {
				t.Fatal("repo must not be called")
				return nil, nil
			},
		})
		for _, tz := range []string{"", "   ", "Local", "local", "  LOCAL  ", "Mars/Olympus", strings.Repeat("a", 65)} {
			_, err := uc.Update(ctx, 1, domain.CompanyPatch{Timezone: strPtr(tz)})
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("timezone %q: expected ErrValidation, got %v", tz, err)
			}
		}
	})

	t.Run("negative threshold rejected and zero allowed", func(t *testing.T) {
		repo := &companyRepoStub{}
		uc := usecase.NewCompanyUsecase(repo)

		_, err := uc.Update(ctx, 1, domain.CompanyPatch{NoReplyThreshold: durPtr(-time.Second)})
		if !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("expected ErrValidation for negative threshold, got %v", err)
		}

		comp, err := uc.Update(ctx, 1, domain.CompanyPatch{NoReplyThreshold: durPtr(0)})
		if err != nil {
			t.Fatalf("expected zero threshold to be allowed, got %v", err)
		}
		if comp.NoReplyThreshold != 0 || repo.updatedPatch.NoReplyThreshold == nil || *repo.updatedPatch.NoReplyThreshold != 0 {
			t.Fatalf("unexpected result: comp=%+v patch=%+v", comp, repo.updatedPatch)
		}
	})

	t.Run("partial and full valid updates trim values without mutating caller", func(t *testing.T) {
		repo := &companyRepoStub{}
		uc := usecase.NewCompanyUsecase(repo)

		rawName := "  " + strings.Repeat("б", 255) + "  "
		rawTZ := "  Europe/Moscow  "
		rawThreshold := 30 * time.Minute

		comp, err := uc.Update(ctx, 5, domain.CompanyPatch{
			Name:             &rawName,
			Timezone:         &rawTZ,
			NoReplyThreshold: &rawThreshold,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if repo.updatedID != 5 {
			t.Fatalf("expected updatedID=5, got %d", repo.updatedID)
		}
		wantName := strings.Repeat("б", 255)
		if comp.Name != wantName || comp.Timezone != "Europe/Moscow" || comp.NoReplyThreshold != 30*time.Minute {
			t.Fatalf("unexpected updated company: %+v", comp)
		}
		if rawName != "  "+wantName+"  " || rawTZ != "  Europe/Moscow  " {
			t.Fatalf("caller pointers must not be mutated")
		}
	})

	t.Run("rbac rejects manager and cross-company owner, allows same-company owner", func(t *testing.T) {
		empID := int64(10)
		managerCtx := domain.WithAuthClaims(ctx, domain.AuthClaims{
			UserID:     2,
			CompanyID:  1,
			Role:       domain.RoleManager,
			EmployeeID: &empID,
		})
		crossOwnerCtx := domain.WithAuthClaims(ctx, domain.AuthClaims{
			UserID:    3,
			CompanyID: 2,
			Role:      domain.RoleOwner,
		})
		sameOwnerCtx := domain.WithAuthClaims(ctx, domain.AuthClaims{
			UserID:    1,
			CompanyID: 1,
			Role:      domain.RoleOwner,
		})

		repo := &companyRepoStub{}
		uc := usecase.NewCompanyUsecase(repo)

		if _, err := uc.Update(managerCtx, 1, domain.CompanyPatch{Name: strPtr("New")}); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("manager: expected ErrForbidden, got %v", err)
		}
		if _, err := uc.Update(crossOwnerCtx, 1, domain.CompanyPatch{Name: strPtr("New")}); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("cross-company owner: expected ErrForbidden, got %v", err)
		}
		comp, err := uc.Update(sameOwnerCtx, 1, domain.CompanyPatch{Name: strPtr("  New Name  ")})
		if err != nil || comp.Name != "New Name" {
			t.Fatalf("same-company owner: expected success, got comp=%+v err=%v", comp, err)
		}
	})

	t.Run("not found and nil company response", func(t *testing.T) {
		ucNotFound := usecase.NewCompanyUsecase(&companyRepoStub{
			updateFn: func(context.Context, int64, domain.CompanyPatch) (*domain.Company, error) {
				return nil, domain.ErrNotFound
			},
		})
		if _, err := ucNotFound.Update(ctx, 99, domain.CompanyPatch{Name: strPtr("Acme")}); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}

		ucNilResp := usecase.NewCompanyUsecase(&companyRepoStub{
			updateFn: func(context.Context, int64, domain.CompanyPatch) (*domain.Company, error) {
				return nil, nil
			},
		})
		if _, err := ucNilResp.Update(ctx, 99, domain.CompanyPatch{Name: strPtr("Acme")}); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for nil response, got %v", err)
		}
	})

	t.Run("nil repository fails closed", func(t *testing.T) {
		uc := usecase.NewCompanyUsecase(nil)
		if _, err := uc.Update(ctx, 1, domain.CompanyPatch{Name: strPtr("Acme")}); err == nil {
			t.Fatal("expected error for nil repository")
		}

		var typedNil *companyRepoStub
		ucTypedNil := usecase.NewCompanyUsecase(typedNil)
		if _, err := ucTypedNil.Update(ctx, 1, domain.CompanyPatch{Name: strPtr("Acme")}); err == nil {
			t.Fatal("expected error for typed-nil repository")
		}
	})
}
