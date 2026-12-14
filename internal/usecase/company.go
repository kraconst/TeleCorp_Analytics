package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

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

func (u *CompanyUsecase) Update(ctx context.Context, id int64, patch domain.CompanyPatch) (*domain.Company, error) {
	if id <= 0 {
		return nil, fmt.Errorf("%w: invalid company id", domain.ErrValidation)
	}
	if err := requireOwner(ctx, id); err != nil {
		return nil, err
	}
	if patch.Name == nil && patch.Timezone == nil && patch.NoReplyThreshold == nil &&
		patch.MaxTagsPerCompany == nil && patch.MaxTagsPerChat == nil {
		return nil, fmt.Errorf("%w: at least one field must be provided", domain.ErrValidation)
	}

	var normalized domain.CompanyPatch

	if patch.Name != nil {
		name := strings.TrimSpace(*patch.Name)
		if name == "" {
			return nil, fmt.Errorf("%w: company name cannot be empty", domain.ErrValidation)
		}
		if utf8.RuneCountInString(name) > 255 {
			return nil, fmt.Errorf("%w: company name must be at most 255 characters", domain.ErrValidation)
		}
		normalized.Name = &name
	}

	if patch.Timezone != nil {
		tz := strings.TrimSpace(*patch.Timezone)
		if tz == "" || strings.EqualFold(tz, "Local") || utf8.RuneCountInString(tz) > 64 {
			return nil, fmt.Errorf("%w: invalid timezone '%s'", domain.ErrValidation, tz)
		}
		if _, err := time.LoadLocation(tz); err != nil {
			return nil, fmt.Errorf("%w: invalid timezone '%s'", domain.ErrValidation, tz)
		}
		normalized.Timezone = &tz
	}

	if patch.NoReplyThreshold != nil {
		if *patch.NoReplyThreshold < 0 {
			return nil, fmt.Errorf("%w: no_reply_threshold cannot be negative", domain.ErrValidation)
		}
		threshold := *patch.NoReplyThreshold
		normalized.NoReplyThreshold = &threshold
	}
	if patch.MaxTagsPerCompany != nil {
		limit := *patch.MaxTagsPerCompany
		if limit < 1 || limit > domain.MaxTagsPerCompanyLimit {
			return nil, fmt.Errorf("%w: max_tags_per_company must be between 1 and %d", domain.ErrValidation, domain.MaxTagsPerCompanyLimit)
		}
		normalized.MaxTagsPerCompany = &limit
	}
	if patch.MaxTagsPerChat != nil {
		limit := *patch.MaxTagsPerChat
		if limit < 1 || limit > domain.MaxTagsPerChatLimit {
			return nil, fmt.Errorf("%w: max_tags_per_chat must be between 1 and %d", domain.ErrValidation, domain.MaxTagsPerChatLimit)
		}
		normalized.MaxTagsPerChat = &limit
	}

	if isNilDependency(u.companies) {
		return nil, errors.New("company repository is not configured")
	}

	comp, err := u.companies.Update(ctx, id, normalized)
	if err != nil {
		return nil, err
	}
	if comp == nil {
		return nil, fmt.Errorf("%w: company not found", domain.ErrNotFound)
	}
	return comp, nil
}
