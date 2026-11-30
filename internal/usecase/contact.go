package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kraconst/GO_server/internal/domain"
)

type ContactUsecase struct {
	contacts ContactRepository
}

func NewContactUsecase(contacts ContactRepository) *ContactUsecase {
	return &ContactUsecase{
		contacts: contacts,
	}
}

func (u *ContactUsecase) Create(ctx context.Context, c domain.Contact) (*domain.Contact, error) {
	if c.CompanyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if c.TelegramUserID <= 0 {
		return nil, fmt.Errorf("%w: invalid telegram_user_id", domain.ErrValidation)
	}
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		return nil, fmt.Errorf("%w: name is required", domain.ErrValidation)
	}
	c.Username = strings.TrimSpace(c.Username)

	if err := requireOwner(ctx, c.CompanyID); err != nil {
		return nil, err
	}
	if isNilDependency(u.contacts) {
		return nil, errors.New("contact repository is not configured")
	}
	id, err := u.contacts.Create(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("usecase create contact: %w", err)
	}

	created, err := u.GetByID(ctx, c.CompanyID, id)
	if err != nil {
		return nil, fmt.Errorf("get created contact: %w", err)
	}
	return created, nil
}

func (u *ContactUsecase) FindOrCreateByTelegramID(ctx context.Context, companyID, tgUserID int64, name, username string) (*domain.Contact, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if tgUserID <= 0 {
		return nil, fmt.Errorf("%w: invalid telegram_user_id", domain.ErrValidation)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("%w: name is required", domain.ErrValidation)
	}
	username = strings.TrimSpace(username)

	if err := requireOwner(ctx, companyID); err != nil {
		return nil, err
	}
	if isNilDependency(u.contacts) {
		return nil, errors.New("contact repository is not configured")
	}
	contact, err := u.contacts.GetByTelegramID(ctx, companyID, tgUserID)
	if err == nil {
		if contact == nil || contact.CompanyID != companyID {
			return nil, fmt.Errorf("%w: contact not found", domain.ErrNotFound)
		}
		return contact, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return nil, fmt.Errorf("usecase find contact: %w", err)
	}

	return u.Create(ctx, domain.Contact{
		CompanyID:      companyID,
		TelegramUserID: tgUserID,
		Name:           name,
		Username:       username,
	})
}

func (u *ContactUsecase) GetByID(ctx context.Context, companyID, id int64) (*domain.Contact, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if id <= 0 {
		return nil, fmt.Errorf("%w: invalid id", domain.ErrValidation)
	}
	if _, err := domain.ManagerEmployee(ctx, companyID); err != nil {
		return nil, err
	}
	if isNilDependency(u.contacts) {
		return nil, errors.New("contact repository is not configured")
	}
	contact, err := u.contacts.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if contact == nil || contact.CompanyID != companyID {
		return nil, fmt.Errorf("%w: contact not found", domain.ErrNotFound)
	}
	return contact, nil
}

func (u *ContactUsecase) ListByCompany(ctx context.Context, companyID int64) ([]domain.Contact, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if _, err := domain.ManagerEmployee(ctx, companyID); err != nil {
		return nil, err
	}
	if isNilDependency(u.contacts) {
		return nil, errors.New("contact repository is not configured")
	}
	contacts, err := u.contacts.ListByCompany(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if contacts == nil {
		return []domain.Contact{}, nil
	}
	return contacts, nil
}
