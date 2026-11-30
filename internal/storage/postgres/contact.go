package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

type ContactStorage struct {
	db *sqlx.DB
}

func NewContactStorage(db *sqlx.DB) *ContactStorage {
	return &ContactStorage{db: db}
}

const contactColumns = `SELECT ct.id, ct.company_id, ct.telegram_user_id, ct.name, ct.username FROM contacts ct`

const contactManagerScope = `EXISTS (
	SELECT 1 FROM chats c
	JOIN accounts a ON a.id = c.account_id AND a.company_id = ct.company_id
	WHERE c.contact_id = ct.id AND a.employee_id = `

// Create inserts a new contact or updates name/username on (company_id, telegram_user_id) conflict, returning the ID.
func (s *ContactStorage) Create(ctx context.Context, c domain.Contact) (int64, error) {
	if err := requireOwnerScope(ctx, c.CompanyID); err != nil {
		return 0, err
	}
	query := `
		INSERT INTO contacts (company_id, telegram_user_id, name, username)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (company_id, telegram_user_id)
		DO UPDATE SET name = EXCLUDED.name, username = EXCLUDED.username
		RETURNING id
	`
	var id int64
	err := s.db.QueryRowContext(ctx, query,
		c.CompanyID,
		c.TelegramUserID,
		c.Name,
		c.Username,
	).Scan(&id)
	if err != nil {
		return 0, mapPgError(fmt.Errorf("upsert contact: %w", err))
	}
	return id, nil
}

// GetByID applies the tenant in authenticated callers' context.
func (s *ContactStorage) GetByID(ctx context.Context, id int64) (*domain.Contact, error) {
	query := contactColumns + ` WHERE ct.id = $1`
	args := []any{id}
	if claims, ok := domain.AuthClaimsFrom(ctx); ok {
		manager, err := domain.ManagerEmployee(ctx, claims.CompanyID)
		if err != nil {
			return nil, err
		}
		query += ` AND ct.company_id = $2`
		args = append(args, claims.CompanyID)
		if manager != nil {
			query += ` AND ` + contactManagerScope + `$3)`
			args = append(args, *manager)
		}
	}
	var contact domain.Contact
	err := s.db.GetContext(ctx, &contact, query, args...)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("select contact by id: %w", err)
	}
	return &contact, nil
}

// GetByTelegramID returns a contact by company ID and Telegram user ID.
func (s *ContactStorage) GetByTelegramID(ctx context.Context, companyID, tgUserID int64) (*domain.Contact, error) {
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	query := contactColumns + ` WHERE ct.company_id = $1 AND ct.telegram_user_id = $2`
	args := []any{companyID, tgUserID}
	if manager != nil {
		query += ` AND ` + contactManagerScope + `$3)`
		args = append(args, *manager)
	}
	var contact domain.Contact
	err = s.db.GetContext(ctx, &contact, query, args...)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("select contact by telegram id: %w", err)
	}
	return &contact, nil
}

// ListByCompany returns all contacts belonging to the given company.
func (s *ContactStorage) ListByCompany(ctx context.Context, companyID int64) ([]domain.Contact, error) {
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	query := contactColumns + ` WHERE ct.company_id = $1`
	args := []any{companyID}
	if manager != nil {
		query += ` AND ` + contactManagerScope + `$2)`
		args = append(args, *manager)
	}
	query += ` ORDER BY ct.id ASC`
	contacts := make([]domain.Contact, 0)
	err = s.db.SelectContext(ctx, &contacts, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list contacts by company: %w", err)
	}
	return contacts, nil
}
