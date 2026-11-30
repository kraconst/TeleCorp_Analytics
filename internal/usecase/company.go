package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

type CompanyUsecase struct {
	companies CompanyRepository
}

func NewCompanyUsecase(companies CompanyRepository) *CompanyUsecase {
	return &CompanyUsecase{companies: companies}
}

func (u *CompanyUsecase) Create(ctx context.Context, comp domain.Company) (int64, error) {
	comp, err := normalizeCompany(comp)
	if err != nil {
		return 0, err
	}
	if claims, ok := domain.AuthClaimsFrom(ctx); ok {
		if err := requireOwner(ctx, claims.CompanyID); err != nil {
			return 0, err
		}
	}
	if isNilDependency(u.companies) {
		return 0, errors.New("company repository is not configured")
	}
	return u.companies.Create(ctx, comp)
}

func normalizeCompany(comp domain.Company) (domain.Company, error) {
	name := strings.TrimSpace(comp.Name)
	if name == "" {
		return domain.Company{}, fmt.Errorf("%w: company name is required", domain.ErrValidation)
	}
	if comp.NoReplyThreshold < 0 {
		return domain.Company{}, fmt.Errorf("%w: no_reply_threshold cannot be negative", domain.ErrValidation)
	}
	tz := strings.TrimSpace(comp.Timezone)
	if tz != "" {
		if strings.EqualFold(tz, "Local") {
			return domain.Company{}, fmt.Errorf("%w: invalid timezone '%s'", domain.ErrValidation, tz)
		}
		if _, err := time.LoadLocation(tz); err != nil {
			return domain.Company{}, fmt.Errorf("%w: invalid timezone '%s'", domain.ErrValidation, tz)
		}
	}
	comp.Timezone = tz
	comp.Name = name
	return comp, nil
}

func (u *CompanyUsecase) GetByID(ctx context.Context, id int64) (*domain.Company, error) {
	if id <= 0 {
		return nil, fmt.Errorf("%w: invalid company id", domain.ErrValidation)
	}
	if claims, ok := domain.AuthClaimsFrom(ctx); ok && claims.CompanyID != id {
		return nil, fmt.Errorf("%w: company not found", domain.ErrNotFound)
	}
	if _, err := domain.ManagerEmployee(ctx, id); err != nil {
		return nil, err
	}
	if isNilDependency(u.companies) {
		return nil, errors.New("company repository is not configured")
	}
	return u.companies.GetByID(ctx, id)
}
