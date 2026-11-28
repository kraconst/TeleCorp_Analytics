package usecase_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type companyRepoStub struct {
	created domain.Company
}

func (s *companyRepoStub) Create(_ context.Context, c domain.Company) (int64, error) {
	s.created = c
	return 1, nil
}

func (s *companyRepoStub) GetByID(context.Context, int64) (*domain.Company, error) {
	return nil, domain.ErrNotFound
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
