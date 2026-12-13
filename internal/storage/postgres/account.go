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

type AccountStorage struct {
	db *sqlx.DB
}

func NewAccountStorage(db *sqlx.DB) *AccountStorage {
	return &AccountStorage{db: db}
}

func (s *AccountStorage) Create(ctx context.Context, acc domain.Account) (int64, error) {
	if err := requireOwnerScope(ctx, acc.CompanyID); err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	if err := lockActiveAccountEmployee(ctx, tx, acc.CompanyID, acc.EmployeeID); err != nil {
		return 0, err
	}

	query := `
		INSERT INTO accounts (company_id, employee_id, phone, username, telegram_user_id, status, session, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id
	`
	var id int64
	createdAt := acc.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	err = tx.QueryRowContext(ctx, query,
		acc.CompanyID,
		acc.EmployeeID,
		acc.Phone,
		acc.Username,
		acc.TelegramUserID,
		acc.Status,
		acc.Session,
		createdAt,
	).Scan(&id)
	if err != nil {
		return 0, mapPgError(fmt.Errorf("insert account: %w", err))
	}

	// Записываем первоначальное назначение ответственного сотрудника
	if acc.EmployeeID > 0 {
		assignQuery := `
			INSERT INTO account_assignments (account_id, employee_id, from_time)
			VALUES ($1, $2, $3)
		`
		if _, err := tx.ExecContext(ctx, assignQuery, id, acc.EmployeeID, createdAt); err != nil {
			return 0, mapPgError(fmt.Errorf("insert initial assignment: %w", err))
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit tx: %w", err)
	}
	return id, nil
}

func (s *AccountStorage) GetByID(ctx context.Context, id int64) (*domain.Account, error) {
	query := `
		SELECT a.id, a.company_id, a.employee_id, a.phone, a.username,
		       COALESCE(e.name, '') AS employee_name,
		       a.telegram_user_id, a.status, NULL::bytea AS session, a.last_activity_at, a.created_at
		FROM accounts a
		LEFT JOIN employees e ON a.employee_id = e.id AND e.company_id = a.company_id
		WHERE a.id = $1
	`
	args := []any{id}
	var manager *int64
	if claims, ok := domain.AuthClaimsFrom(ctx); ok {
		var err error
		manager, err = domain.ManagerEmployee(ctx, claims.CompanyID)
		if err != nil {
			return nil, err
		}
		query += " AND a.company_id = $2"
		args = append(args, claims.CompanyID)
	}
	var acc domain.Account
	err := s.db.GetContext(ctx, &acc, query, args...)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("select account by id: %w", err)
	}
	if manager != nil && acc.EmployeeID != *manager {
		return nil, domain.ErrForbidden
	}
	return &acc, nil
}

func (s *AccountStorage) ListByCompany(ctx context.Context, companyID int64) ([]domain.Account, error) {
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if manager != nil {
		return s.ListByEmployee(ctx, companyID, *manager)
	}
	query := `
		SELECT a.id, a.company_id, a.employee_id, a.phone, a.username,
		       COALESCE(e.name, '') AS employee_name,
		       a.telegram_user_id, a.status, NULL::bytea AS session, a.last_activity_at, a.created_at
		FROM accounts a
		LEFT JOIN employees e ON a.employee_id = e.id AND e.company_id = a.company_id
		WHERE a.company_id = $1
		ORDER BY a.id ASC
	`
	accounts := make([]domain.Account, 0)
	err = s.db.SelectContext(ctx, &accounts, query, companyID)
	if err != nil {
		return nil, fmt.Errorf("list accounts by company: %w", err)
	}
	return accounts, nil
}

func (s *AccountStorage) ListByEmployee(ctx context.Context, companyID, employeeID int64) ([]domain.Account, error) {
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if manager != nil && *manager != employeeID {
		return nil, domain.ErrForbidden
	}
	query := `
		SELECT a.id, a.company_id, a.employee_id, a.phone, a.username,
		       COALESCE(e.name, '') AS employee_name,
		       a.telegram_user_id, a.status, NULL::bytea AS session, a.last_activity_at, a.created_at
		FROM accounts a
		JOIN employees e ON a.employee_id = e.id AND e.company_id = a.company_id
		WHERE a.company_id = $1 AND a.employee_id = $2
		ORDER BY a.id ASC
	`
	accounts := make([]domain.Account, 0)
	err = s.db.SelectContext(ctx, &accounts, query, companyID, employeeID)
	if err != nil {
		return nil, fmt.Errorf("list accounts by employee: %w", err)
	}
	return accounts, nil
}

func (s *AccountStorage) UpdateStatus(ctx context.Context, companyID, id int64, status domain.AccountStatus) error {
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return err
	}
	query := `UPDATE accounts SET status = $1 WHERE id = $2 AND company_id = $3`
	res, err := s.db.ExecContext(ctx, query, status, id, companyID)
	if err != nil {
		return fmt.Errorf("update account status: %w", err)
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

func (s *AccountStorage) LoadSession(ctx context.Context, companyID, accountID int64) ([]byte, error) {
	if err := validateTelegramAccountIDs(companyID, accountID); err != nil {
		return nil, err
	}
	const query = `SELECT session FROM accounts WHERE company_id = $1 AND id = $2`
	var data []byte
	if err := s.db.GetContext(ctx, &data, query, companyID, accountID); err != nil {
		return nil, mapPgError(fmt.Errorf("load account session: %w", err))
	}
	return data, nil
}

func (s *AccountStorage) UpdateSession(ctx context.Context, companyID, accountID int64, data []byte) error {
	const query = `UPDATE accounts SET session = $3 WHERE company_id = $1 AND id = $2 RETURNING id`
	return s.updateTelegramAccount(ctx, query, "update account session", companyID, accountID, data)
}

func (s *AccountStorage) UpdateLastActivity(ctx context.Context, companyID, accountID int64, at time.Time) error {
	if at.IsZero() {
		return fmt.Errorf("%w: missing account activity time", domain.ErrValidation)
	}
	const query = `
		UPDATE accounts
		SET last_activity_at = GREATEST(last_activity_at, $3)
		WHERE company_id = $1 AND id = $2
		RETURNING id
	`
	return s.updateTelegramAccount(ctx, query, "update account activity", companyID, accountID, at.UTC())
}

func (s *AccountStorage) UpdateSessionStatus(ctx context.Context, companyID, accountID int64, status domain.AccountStatus) error {
	if status != domain.StatusDisconnected && status != domain.StatusBanned {
		return fmt.Errorf("%w: invalid Telegram session status", domain.ErrValidation)
	}
	const query = `UPDATE accounts SET status = $3 WHERE company_id = $1 AND id = $2 RETURNING id`
	return s.updateTelegramAccount(ctx, query, "update account session status", companyID, accountID, status)
}

// Disconnect atomically clears the stored Telegram session and marks the
// account disconnected. telegram_user_id and all history (chats, messages,
// contacts, alerts) are preserved; repeating the call succeeds.
func (s *AccountStorage) Disconnect(ctx context.Context, companyID, accountID int64) error {
	if err := validateTelegramAccountIDs(companyID, accountID); err != nil {
		return err
	}
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return err
	}
	const query = `
		UPDATE accounts
		SET session = NULL, status = 'disconnected'
		WHERE company_id = $1 AND id = $2
		RETURNING id
	`
	var id int64
	if err := s.db.GetContext(ctx, &id, query, companyID, accountID); err != nil {
		return mapPgError(fmt.Errorf("disconnect account: %w", err))
	}
	return nil
}

func (s *AccountStorage) updateTelegramAccount(ctx context.Context, query, operation string, companyID, accountID int64, value any) error {
	if err := validateTelegramAccountIDs(companyID, accountID); err != nil {
		return err
	}
	var id int64
	if err := s.db.GetContext(ctx, &id, query, companyID, accountID, value); err != nil {
		return mapPgError(fmt.Errorf("%s: %w", operation, err))
	}
	return nil
}

func validateTelegramAccountIDs(companyID, accountID int64) error {
	if companyID <= 0 || accountID <= 0 {
		return fmt.Errorf("%w: invalid company_id or account_id", domain.ErrValidation)
	}
	return nil
}

func (s *AccountStorage) AssignEmployee(ctx context.Context, companyID, accountID, employeeID int64) error {
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return err
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Employee locks precede account locks in every assignment transaction.
	if err := lockActiveAccountEmployee(ctx, tx, companyID, employeeID); err != nil {
		return err
	}
	var accID int64
	if err := tx.GetContext(ctx, &accID, `SELECT id FROM accounts WHERE id = $1 AND company_id = $2 FOR UPDATE`, accountID, companyID); err != nil {
		return mapPgError(fmt.Errorf("lock account for update: %w", err))
	}
	if err := writeAccountAssignment(ctx, tx, companyID, accountID, employeeID, time.Now().UTC()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return mapPgError(fmt.Errorf("commit tx: %w", err))
	}
	return nil
}

// writeAccountAssignment requires a locked account and a locked active destination.
func writeAccountAssignment(ctx context.Context, tx *sqlx.Tx, companyID, accountID, employeeID int64, now time.Time) error {
	// Закрываем предыдущее активное назначение
	closeQuery := `
		UPDATE account_assignments
		SET to_time = $1
		WHERE account_id = $2 AND to_time IS NULL
	`
	if _, err := tx.ExecContext(ctx, closeQuery, now, accountID); err != nil {
		return mapPgError(fmt.Errorf("close previous assignment: %w", err))
	}

	// Создаем новую запись назначения
	insertQuery := `
		INSERT INTO account_assignments (account_id, employee_id, from_time)
		VALUES ($1, $2, $3)
	`
	if _, err := tx.ExecContext(ctx, insertQuery, accountID, employeeID, now); err != nil {
		return mapPgError(fmt.Errorf("insert new assignment: %w", err))
	}

	// Обновляем текущего ответственного в таблице accounts
	updateAccQuery := `UPDATE accounts SET employee_id = $1 WHERE id = $2 AND company_id = $3`
	if _, err := tx.ExecContext(ctx, updateAccQuery, employeeID, accountID, companyID); err != nil {
		return mapPgError(fmt.Errorf("update account employee_id: %w", err))
	}

	return nil
}

func lockActiveAccountEmployee(ctx context.Context, tx *sqlx.Tx, companyID, employeeID int64) error {
	const query = `SELECT is_active FROM employees WHERE company_id = $1 AND id = $2 FOR SHARE`
	var active bool
	if err := tx.GetContext(ctx, &active, query, companyID, employeeID); err != nil {
		return mapPgError(fmt.Errorf("lock account employee: %w", err))
	}
	if !active {
		return fmt.Errorf("%w: employee is inactive", domain.ErrValidation)
	}
	return nil
}
