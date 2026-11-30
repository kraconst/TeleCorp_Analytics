package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

type UserStorage struct {
	db *sqlx.DB
}

func NewUserStorage(db *sqlx.DB) *UserStorage {
	return &UserStorage{db: db}
}

func (s *UserStorage) Create(ctx context.Context, u domain.User) (int64, error) {
	user, err := insertUser(ctx, s.db, u)
	return user.ID, err
}

func insertUser(ctx context.Context, db sqlx.QueryerContext, u domain.User) (domain.User, error) {
	const query = `
		INSERT INTO users (company_id, email, password_hash, role, employee_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, company_id, email, role, employee_id, created_at
	`
	createdAt := u.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	role := u.Role
	if role == "" {
		role = domain.RoleManager
	}

	var user domain.User
	err := sqlx.GetContext(ctx, db, &user, query,
		u.CompanyID,
		normalizeUserEmail(u.Email),
		u.PasswordHash,
		role,
		u.EmployeeID,
		createdAt,
	)
	if err != nil {
		return domain.User{}, authStorageError("insert user", err)
	}
	return user, nil
}

func normalizeUserEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func (s *UserStorage) GetByID(ctx context.Context, id int64) (*domain.User, error) {
	query := `
		SELECT id, company_id, email, password_hash, role, employee_id, created_at
		FROM users
		WHERE id = $1
	`
	var u domain.User
	err := s.db.GetContext(ctx, &u, query, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("select user by id: %w", err)
	}
	return &u, nil
}

func (s *UserStorage) GetByEmail(ctx context.Context, email string) (*domain.User, error) {
	const query = `
		SELECT id, company_id, email, password_hash, role, employee_id, created_at
		FROM users
		WHERE LOWER(email) = $1
	`
	var u domain.User
	if err := s.db.GetContext(ctx, &u, query, normalizeUserEmail(email)); err != nil {
		return nil, authStorageError("select user by email", err)
	}
	return &u, nil
}

func (s *UserStorage) ListByCompany(ctx context.Context, companyID int64) ([]domain.User, error) {
	query := `
		SELECT id, company_id, email, password_hash, role, employee_id, created_at
		FROM users
		WHERE company_id = $1
		ORDER BY id ASC
	`
	users := make([]domain.User, 0)
	err := s.db.SelectContext(ctx, &users, query, companyID)
	if err != nil {
		return nil, fmt.Errorf("list users by company: %w", err)
	}
	return users, nil
}
