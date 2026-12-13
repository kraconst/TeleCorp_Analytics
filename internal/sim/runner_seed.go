package sim

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
	"github.com/kraconst/GO_server/internal/usecase"
	"golang.org/x/crypto/bcrypt"
)

func newSandboxCompany(name string) (domain.Company, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || strings.IndexByte(name, 0) >= 0 || utf8.RuneCountInString(name) > 255 {
		return domain.Company{}, fmt.Errorf("%w: invalid sandbox company name", domain.ErrValidation)
	}
	return domain.Company{Name: name, Timezone: "UTC", NoReplyThreshold: domain.DefaultNoReplyThreshold}, nil
}

type seeder struct {
	registration   *postgres.UserStorage
	employees      *usecase.EmployeeUsecase
	users          *usecase.UserUsecase
	accounts       *postgres.AccountStorage
	accountUsecase *usecase.AccountUsecase
	auth           *usecase.AuthUsecase
}

func newSeeder(db *sqlx.DB, tokens *usecase.JWT) seeder {
	companies := postgres.NewCompanyStorage(db)
	employees := postgres.NewEmployeeStorage(db)
	users := postgres.NewUserStorage(db)
	accounts := postgres.NewAccountStorage(db)
	seed := seeder{registration: users, employees: usecase.NewEmployeeUsecase(employees), users: usecase.NewUserUsecase(users, employees), accounts: accounts, accountUsecase: usecase.NewAccountUsecase(accounts, employees)}
	if tokens != nil {
		seed.auth = usecase.NewAuthUsecase(users, companies, tokens)
	}
	return seed
}

// This check saves provider calls on known conflicts. The unique index still
// arbitrates races with registrations made after the check.
func (s seeder) checkLoginsAvailable(ctx context.Context, logins []Login) error {
	for _, login := range logins {
		_, err := s.users.GetByEmail(ctx, login.Email)
		if err == nil {
			return fmt.Errorf("%w: a sandbox login is already in use", domain.ErrConflict)
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("check sandbox login availability: %w", err)
		}
	}
	return nil
}

func (s seeder) owner(ctx context.Context, r *RunResult, company domain.Company, login Login) error {
	const name = "Владелец песочницы"
	if s.auth != nil {
		registration, err := s.auth.Register(ctx, usecase.RegisterInput{Company: company, OwnerName: name, Email: login.Email, Password: login.Password})
		if err != nil {
			return err
		}
		r.CompanyID = registration.Company.ID
		login.EmployeeID = *registration.User.EmployeeID
	} else {
		// Register atomically persists the company, employee, and hashed login
		// even when token issuance is disabled.
		hash, err := bcrypt.GenerateFromPassword([]byte(login.Password), bcrypt.DefaultCost)
		if err != nil {
			return fmt.Errorf("hash sandbox owner password: %w", err)
		}
		created, owner, err := s.registration.Register(ctx, company,
			domain.Employee{Name: name, Position: "Владелец", IsActive: true},
			domain.User{Email: login.Email, PasswordHash: string(hash)})
		if err != nil {
			return err
		}
		r.CompanyID = created.ID
		login.EmployeeID = *owner.EmployeeID
	}
	r.Owner = login
	return nil
}

func (s seeder) manager(ctx context.Context, r *RunResult, p Persona, login Login) error {
	employee, err := s.employees.Create(ctx, usecase.CreateEmployeeInput{CompanyID: r.CompanyID, Name: p.Name, Position: p.Position})
	if err != nil {
		return fmt.Errorf("create employee: %w", err)
	}
	login.EmployeeID = employee.ID
	// InviteManager uses a transaction to verify the active employee when assigning the role.
	if s.auth != nil {
		_, err = s.auth.InviteManager(ctx, r.CompanyID, usecase.InviteManagerInput{Email: login.Email, Password: login.Password, EmployeeID: employee.ID})
	} else {
		_, err = s.users.CreateWithPassword(ctx, domain.User{CompanyID: r.CompanyID, Role: domain.RoleManager, EmployeeID: &employee.ID, Email: login.Email}, login.Password)
	}
	if err != nil {
		return fmt.Errorf("create manager login: %w", err)
	}
	r.Managers = append(r.Managers, login)
	account, err := s.accountUsecase.Create(ctx, usecase.CreateAccountInput{CompanyID: r.CompanyID, EmployeeID: employee.ID, Phone: p.Phone, Username: p.Username})
	if err != nil {
		return fmt.Errorf("create account: %w", err)
	}
	r.AccountIDs = append(r.AccountIDs, account.ID)
	return s.accounts.UpdateStatus(ctx, r.CompanyID, account.ID, domain.StatusActive)
}
