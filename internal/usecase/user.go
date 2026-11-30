package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kraconst/GO_server/internal/domain"
)

type UserUsecase struct {
	users     UserRepository
	employees EmployeeRepository
}

func NewUserUsecase(users UserRepository, employees EmployeeRepository) *UserUsecase {
	return &UserUsecase{
		users:     users,
		employees: employees,
	}
}

func (u *UserUsecase) Create(ctx context.Context, user domain.User) (int64, error) {
	if user.CompanyID <= 0 {
		return 0, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	email := normalizeEmail(user.Email)
	if email == "" {
		return 0, fmt.Errorf("%w: email is required", domain.ErrValidation)
	}
	user.Email = email
	if strings.TrimSpace(user.PasswordHash) == "" {
		return 0, fmt.Errorf("%w: password_hash is required", domain.ErrValidation)
	}
	if user.Role == "" {
		user.Role = domain.RoleManager
	} else if user.Role != domain.RoleOwner && user.Role != domain.RoleManager {
		return 0, fmt.Errorf("%w: invalid role '%s'", domain.ErrValidation, user.Role)
	}
	if err := requireOwner(ctx, user.CompanyID); err != nil {
		return 0, err
	}

	if user.EmployeeID != nil {
		if *user.EmployeeID <= 0 {
			return 0, fmt.Errorf("%w: invalid employee_id", domain.ErrValidation)
		}
		if _, err := activeCompanyEmployee(ctx, u.employees, user.CompanyID, *user.EmployeeID); err != nil {
			return 0, err
		}
	}
	if isNilDependency(u.users) {
		return 0, errors.New("user repository is not configured")
	}

	return u.users.Create(ctx, user)
}

func (u *UserUsecase) CreateWithPassword(ctx context.Context, user domain.User, password string) (int64, error) {
	email, err := validateEmail(user.Email)
	if err != nil {
		return 0, err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return 0, err
	}
	user.Email = email
	user.PasswordHash = hash
	return u.Create(ctx, user)
}

func (u *UserUsecase) GetByID(ctx context.Context, companyID, id int64) (*domain.User, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if id <= 0 {
		return nil, fmt.Errorf("%w: invalid id", domain.ErrValidation)
	}
	if err := requireOwner(ctx, companyID); err != nil {
		return nil, err
	}
	if isNilDependency(u.users) {
		return nil, errors.New("user repository is not configured")
	}
	user, err := u.users.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if user == nil || user.CompanyID != companyID {
		return nil, fmt.Errorf("%w: user not found", domain.ErrNotFound)
	}
	return user, nil
}

func (u *UserUsecase) GetByEmail(ctx context.Context, email string) (*domain.User, error) {
	email = normalizeEmail(email)
	if email == "" {
		return nil, fmt.Errorf("%w: email is required", domain.ErrValidation)
	}
	claims, authenticated := domain.AuthClaimsFrom(ctx)
	if authenticated {
		if err := requireOwner(ctx, claims.CompanyID); err != nil {
			return nil, err
		}
	}
	if isNilDependency(u.users) {
		return nil, errors.New("user repository is not configured")
	}
	user, err := u.users.GetByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if user == nil || (authenticated && user.CompanyID != claims.CompanyID) {
		return nil, fmt.Errorf("%w: user not found", domain.ErrNotFound)
	}
	return user, nil
}

func (u *UserUsecase) ListByCompany(ctx context.Context, companyID int64) ([]domain.User, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if err := requireOwner(ctx, companyID); err != nil {
		return nil, err
	}
	if isNilDependency(u.users) {
		return nil, errors.New("user repository is not configured")
	}
	users, err := u.users.ListByCompany(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if users == nil {
		return []domain.User{}, nil
	}
	return users, nil
}
