package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

type EmployeeStorage struct {
	db *sqlx.DB
}

func NewEmployeeStorage(db *sqlx.DB) *EmployeeStorage {
	return &EmployeeStorage{db: db}
}

func (s *EmployeeStorage) Create(ctx context.Context, emp domain.Employee) (int64, error) {
	query := `
		INSERT INTO employees (company_id, name, position, is_active)
		VALUES ($1, $2, $3, $4)
		RETURNING id
	`
	var id int64
	err := s.db.QueryRowContext(ctx, query,
		emp.CompanyID,
		emp.Name,
		emp.Position,
		emp.IsActive,
	).Scan(&id)
	if err != nil {
		return 0, mapPgError(fmt.Errorf("insert employee: %w", err))
	}
	return id, nil
}

func (s *EmployeeStorage) GetByID(ctx context.Context, id int64) (*domain.Employee, error) {
	query := `
		SELECT id, company_id, name, position, is_active
		FROM employees
		WHERE id = $1
	`
	var emp domain.Employee
	err := s.db.GetContext(ctx, &emp, query, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("select employee by id: %w", err)
	}
	return &emp, nil
}

func (s *EmployeeStorage) ListByCompany(ctx context.Context, companyID int64) ([]domain.Employee, error) {
	query := `
		SELECT id, company_id, name, position, is_active
		FROM employees
		WHERE company_id = $1
		ORDER BY id ASC
	`
	employees := make([]domain.Employee, 0)
	err := s.db.SelectContext(ctx, &employees, query, companyID)
	if err != nil {
		return nil, fmt.Errorf("list employees by company: %w", err)
	}
	return employees, nil
}

func (s *EmployeeStorage) Update(ctx context.Context, emp domain.Employee) error {
	query := `
		UPDATE employees
		SET name = $1, position = $2
		WHERE id = $3 AND company_id = $4
	`
	res, err := s.db.ExecContext(ctx, query, emp.Name, emp.Position, emp.ID, emp.CompanyID)
	if err != nil {
		return mapPgError(fmt.Errorf("update employee: %w", err))
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check rows affected: %w", err)
	}
	if rows == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *EmployeeStorage) Deactivate(ctx context.Context, companyID, id int64, transfers []domain.AccountTransfer) error {
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return err
	}
	destinations := make(map[int64]int64, len(transfers))
	employeeIDs := []int64{id}
	for _, transfer := range transfers {
		if transfer.AccountID <= 0 || transfer.EmployeeID <= 0 || transfer.EmployeeID == id {
			return fmt.Errorf("%w: invalid account transfer", domain.ErrValidation)
		}
		if _, duplicate := destinations[transfer.AccountID]; duplicate {
			return fmt.Errorf("%w: duplicate account transfer", domain.ErrValidation)
		}
		destinations[transfer.AccountID] = transfer.EmployeeID
		employeeIDs = append(employeeIDs, transfer.EmployeeID)
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin employee deactivation: %w", err)
	}
	defer tx.Rollback()

	// Lock employees first to prevent a new assignment to the departing employee
	// while this transaction checks the account list.
	const employeesQuery = `
		SELECT id, is_active FROM employees
		WHERE company_id = $1 AND id = ANY($2::bigint[])
		ORDER BY id FOR NO KEY UPDATE
	`
	var employees []struct {
		ID     int64 `db:"id"`
		Active bool  `db:"is_active"`
	}
	if err := tx.SelectContext(ctx, &employees, employeesQuery, companyID, employeeIDs); err != nil {
		return mapPgError(fmt.Errorf("lock employees for handover: %w", err))
	}
	activeByEmployee := make(map[int64]bool, len(employees))
	for _, employee := range employees {
		activeByEmployee[employee.ID] = employee.Active
	}
	sourceActive, exists := activeByEmployee[id]
	if !exists {
		return domain.ErrNotFound
	}
	var isOwner bool
	const ownerQuery = `SELECT EXISTS (SELECT 1 FROM users WHERE company_id = $1 AND employee_id = $2 AND role = 'owner')`
	if err := tx.GetContext(ctx, &isOwner, ownerQuery, companyID, id); err != nil {
		return mapPgError(fmt.Errorf("check departing employee role: %w", err))
	}
	if isOwner {
		return fmt.Errorf("%w: company owner cannot be deactivated", domain.ErrConflict)
	}

	var accountIDs []int64
	const accountsQuery = `SELECT id FROM accounts WHERE company_id = $1 AND employee_id = $2 ORDER BY id FOR UPDATE`
	if err := tx.SelectContext(ctx, &accountIDs, accountsQuery, companyID, id); err != nil {
		return mapPgError(fmt.Errorf("lock accounts for handover: %w", err))
	}
	if !sourceActive && len(accountIDs) == 0 {
		if len(transfers) != 0 {
			return fmt.Errorf("%w: employee has already been deactivated", domain.ErrConflict)
		}
		return nil
	}
	if len(accountIDs) != len(destinations) {
		return fmt.Errorf("%w: employee accounts changed or transfers are incomplete", domain.ErrConflict)
	}
	for _, accountID := range accountIDs {
		employeeID, planned := destinations[accountID]
		if !planned {
			return fmt.Errorf("%w: employee accounts changed or transfers are incomplete", domain.ErrConflict)
		}
		active, exists := activeByEmployee[employeeID]
		if !exists {
			return domain.ErrNotFound
		}
		if !active {
			return fmt.Errorf("%w: destination employee is inactive", domain.ErrValidation)
		}
	}
	now := time.Now().UTC()
	for _, accountID := range accountIDs {
		if err := writeAccountAssignment(ctx, tx, companyID, accountID, destinations[accountID], now); err != nil {
			return err
		}
	}
	const deactivateQuery = `UPDATE employees SET is_active = FALSE WHERE id = $1 AND company_id = $2`
	if _, err := tx.ExecContext(ctx, deactivateQuery, id, companyID); err != nil {
		return mapPgError(fmt.Errorf("deactivate employee: %w", err))
	}
	if err := tx.Commit(); err != nil {
		return mapPgError(fmt.Errorf("commit employee handover: %w", err))
	}
	return nil
}
