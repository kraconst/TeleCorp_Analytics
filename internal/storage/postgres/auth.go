package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

// Register creates a company and its owner together, rolling back if the email is already in use.
func (s *UserStorage) Register(ctx context.Context, company domain.Company, employee domain.Employee, owner domain.User) (domain.Company, domain.User, error) {
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return domain.Company{}, domain.User{}, authStorageError("begin registration", err)
	}
	defer tx.Rollback()

	registeredCompany, registeredOwner, err := registerTx(ctx, tx, company, employee, owner)
	if err != nil {
		return domain.Company{}, domain.User{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Company{}, domain.User{}, authStorageError("commit registration", err)
	}
	return registeredCompany, registeredOwner, nil
}

func registerTx(ctx context.Context, tx *sqlx.Tx, company domain.Company, employee domain.Employee, owner domain.User) (domain.Company, domain.User, error) {
	createdAt := company.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	const insertCompany = `
		INSERT INTO companies (name, timezone, no_reply_threshold, created_at)
		VALUES ($1, $2, $3, $4)
		RETURNING id, name, timezone, no_reply_threshold, max_tags_per_company, max_tags_per_chat, created_at
	`
	var registeredCompany domain.Company
	if err := tx.GetContext(ctx, &registeredCompany, insertCompany, company.Name, company.Timezone, int64(company.NoReplyThreshold), createdAt); err != nil {
		return domain.Company{}, domain.User{}, authStorageError("insert registered company", err)
	}

	const insertEmployee = `
		INSERT INTO employees (company_id, name, position, is_active)
		VALUES ($1, $2, $3, $4)
		RETURNING id
	`
	var employeeID int64
	if err := tx.GetContext(ctx, &employeeID, insertEmployee, registeredCompany.ID, employee.Name, employee.Position, employee.IsActive); err != nil {
		return domain.Company{}, domain.User{}, authStorageError("insert owner employee", err)
	}

	owner.CompanyID = registeredCompany.ID
	owner.EmployeeID = &employeeID
	owner.Role = domain.RoleOwner
	registeredOwner, err := insertUser(ctx, tx, owner)
	if err != nil {
		return domain.Company{}, domain.User{}, err
	}
	return registeredCompany, registeredOwner, nil
}

func (s *UserStorage) GetByCompanyAndID(ctx context.Context, companyID, userID int64) (*domain.User, error) {
	const query = `
		SELECT id, company_id, email, role, employee_id, created_at
		FROM users
		WHERE company_id = $1 AND id = $2
	`
	var user domain.User
	if err := s.db.GetContext(ctx, &user, query, companyID, userID); err != nil {
		return nil, authStorageError("select company user", err)
	}
	return &user, nil
}

// HasActiveManager verifies that the user's current employee link still grants access.
func (s *UserStorage) HasActiveManager(ctx context.Context, companyID, userID, employeeID int64) (bool, error) {
	const query = `
		SELECT EXISTS (
			SELECT 1
			FROM users u
			JOIN employees e ON e.id = u.employee_id AND e.company_id = u.company_id
			WHERE u.company_id = $1 AND u.id = $2 AND e.id = $3
			  AND u.role = 'manager' AND e.is_active
		)
	`
	var active bool
	if err := s.db.GetContext(ctx, &active, query, companyID, userID, employeeID); err != nil {
		return false, authStorageError("check active manager", err)
	}
	return active, nil
}

// InviteManager checks employment and inserts the manager under the same transaction.
func (s *UserStorage) InviteManager(ctx context.Context, user domain.User) (domain.User, error) {
	if user.CompanyID <= 0 || user.EmployeeID == nil || *user.EmployeeID <= 0 {
		return domain.User{}, fmt.Errorf("%w: invalid company or employee", domain.ErrValidation)
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return domain.User{}, authStorageError("begin invitation", err)
	}
	defer tx.Rollback()

	active, err := lockEmployeeActivity(ctx, tx, user.CompanyID, *user.EmployeeID)
	if err != nil {
		return domain.User{}, err
	}
	if !active {
		return domain.User{}, fmt.Errorf("%w: employee is inactive", domain.ErrValidation)
	}

	invited, err := insertManager(ctx, tx, user)
	if err != nil {
		return domain.User{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.User{}, authStorageError("commit invitation", err)
	}
	return invited, nil
}

func insertManager(ctx context.Context, tx *sqlx.Tx, user domain.User) (domain.User, error) {
	user.Role = domain.RoleManager
	return insertUser(ctx, tx, user)
}

func lockEmployeeActivity(ctx context.Context, tx *sqlx.Tx, companyID, employeeID int64) (bool, error) {
	const query = `SELECT is_active FROM employees WHERE company_id = $1 AND id = $2 FOR SHARE`
	var active bool
	if err := tx.GetContext(ctx, &active, query, companyID, employeeID); err != nil {
		return false, authStorageError("lock employee activity", err)
	}
	return active, nil
}

// Authentication queries can include PII and password hashes in database or driver diagnostics.
func authStorageError(operation string, err error) error {
	mapped := mapPgError(err)
	switch {
	case errors.Is(mapped, domain.ErrConflict):
		return fmt.Errorf("%w: email already in use", domain.ErrConflict)
	case errors.Is(mapped, domain.ErrNotFound):
		return domain.ErrNotFound
	case errors.Is(mapped, domain.ErrForbidden):
		return domain.ErrForbidden
	case errors.Is(mapped, domain.ErrValidation):
		return domain.ErrValidation
	case errors.Is(mapped, context.Canceled):
		return fmt.Errorf("%s: %w", operation, context.Canceled)
	case errors.Is(mapped, context.DeadlineExceeded):
		return fmt.Errorf("%s: %w", operation, context.DeadlineExceeded)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%s: PostgreSQL error %s", operation, pgErr.SQLState())
	}
	return fmt.Errorf("%s: database operation failed", operation)
}
