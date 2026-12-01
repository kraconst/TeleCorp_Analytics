package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

// AccountDetails представляет карточку аккаунта с опциональными метриками за период.
type AccountDetails struct {
	domain.Account
	Metrics *domain.AccountMetrics `json:"metrics,omitempty"`
}

type AccountUsecase struct {
	accounts  AccountRepository
	employees EmployeeRepository
	stats     AccountDailyStatsRepository
}

func NewAccountUsecase(accounts AccountRepository, employees EmployeeRepository) *AccountUsecase {
	return &AccountUsecase{
		accounts:  accounts,
		employees: employees,
	}
}

// SetStatsRepository подключает опциональное хранилище дневной статистики для обогащения карточки аккаунта.
func (u *AccountUsecase) SetStatsRepository(stats AccountDailyStatsRepository) {
	u.stats = stats
}

type CreateAccountInput struct {
	CompanyID  int64
	EmployeeID int64
	Phone      string
	Username   string
}

func (u *AccountUsecase) Create(ctx context.Context, input CreateAccountInput) (*domain.Account, error) {
	if input.CompanyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if input.EmployeeID <= 0 {
		return nil, fmt.Errorf("%w: invalid employee_id", domain.ErrValidation)
	}
	phone := strings.TrimSpace(input.Phone)
	if phone == "" {
		return nil, fmt.Errorf("%w: phone is required", domain.ErrValidation)
	}

	if err := requireOwner(ctx, input.CompanyID); err != nil {
		return nil, err
	}
	emp, err := activeCompanyEmployee(ctx, u.employees, input.CompanyID, input.EmployeeID)
	if err != nil {
		return nil, err
	}
	if isNilDependency(u.accounts) {
		return nil, errors.New("account repository is not configured")
	}

	acc := domain.Account{
		CompanyID:    input.CompanyID,
		EmployeeID:   input.EmployeeID,
		Phone:        phone,
		Username:     strings.TrimSpace(input.Username),
		EmployeeName: emp.Name,
		Status:       domain.StatusConnecting,
	}

	id, err := u.accounts.Create(ctx, acc)
	if err != nil {
		return nil, fmt.Errorf("usecase create account: %w", err)
	}

	created, err := accountForCompany(ctx, u.accounts, input.CompanyID, id)
	if err != nil {
		return nil, fmt.Errorf("get created account: %w", err)
	}

	return created, nil
}

func (u *AccountUsecase) GetByID(ctx context.Context, companyID, id int64) (*domain.Account, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if id <= 0 {
		return nil, fmt.Errorf("%w: invalid id", domain.ErrValidation)
	}
	return accountForCompany(ctx, u.accounts, companyID, id)
}

func (u *AccountUsecase) GetDetails(ctx context.Context, companyID, id int64, from, to time.Time) (*AccountDetails, error) {
	acc, err := u.GetByID(ctx, companyID, id)
	if err != nil {
		return nil, err
	}
	details := &AccountDetails{
		Account: *acc,
	}
	if !isNilDependency(u.stats) {
		normFrom, normTo, err := normalizeStatsDateRange(from, to)
		if err != nil {
			return nil, err
		}
		metrics, err := aggregateAccountMetrics(ctx, u.stats, companyID, id, normFrom, normTo)
		if err != nil {
			return nil, err
		}
		details.Metrics = metrics
	}
	return details, nil
}

func (u *AccountUsecase) List(ctx context.Context, companyID int64) ([]domain.Account, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	employee, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if isNilDependency(u.accounts) {
		return nil, errors.New("account repository is not configured")
	}
	if employee != nil {
		return u.accounts.ListByEmployee(ctx, companyID, *employee)
	}
	return u.accounts.ListByCompany(ctx, companyID)
}

func (u *AccountUsecase) AssignEmployee(ctx context.Context, companyID, accountID, employeeID int64) error {
	if companyID <= 0 {
		return fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if accountID <= 0 || employeeID <= 0 {
		return fmt.Errorf("%w: invalid account_id or employee_id", domain.ErrValidation)
	}

	if err := requireOwner(ctx, companyID); err != nil {
		return err
	}
	if _, err := accountForCompany(ctx, u.accounts, companyID, accountID); err != nil {
		return err
	}
	if _, err := activeCompanyEmployee(ctx, u.employees, companyID, employeeID); err != nil {
		return err
	}

	return u.accounts.AssignEmployee(ctx, companyID, accountID, employeeID)
}

func activeCompanyEmployee(ctx context.Context, employees EmployeeRepository, companyID, employeeID int64) (*domain.Employee, error) {
	if isNilDependency(employees) {
		return nil, errors.New("employee repository is not configured")
	}
	emp, err := employees.GetByID(ctx, employeeID)
	if err != nil {
		return nil, err
	}
	if emp == nil {
		return nil, fmt.Errorf("%w: employee not found", domain.ErrNotFound)
	}
	if emp.CompanyID != companyID {
		return nil, fmt.Errorf("%w: employee belongs to a different company", domain.ErrForbidden)
	}
	if !emp.IsActive {
		return nil, fmt.Errorf("%w: employee is inactive", domain.ErrValidation)
	}
	return emp, nil
}
