package postgres

import (
	"context"
	"fmt"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

type AccessLogStorage struct {
	db *sqlx.DB
}

func NewAccessLogStorage(db *sqlx.DB) *AccessLogStorage {
	return &AccessLogStorage{db: db}
}

// RecordMessageRead rechecks user and account ownership before recording the read.
func (s *AccessLogStorage) RecordMessageRead(ctx context.Context, companyID, userID, chatID int64) error {
	if companyID <= 0 || userID <= 0 || chatID <= 0 {
		return fmt.Errorf("%w: invalid access log identifiers", domain.ErrValidation)
	}
	claims, hasClaims := domain.AuthClaimsFrom(ctx)
	if hasClaims && (claims.UserID != userID || claims.CompanyID != companyID) {
		return domain.ErrForbidden
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin access log transaction: %w", err)
	}
	defer tx.Rollback()

	const findUser = `SELECT role, employee_id FROM users WHERE company_id = $1 AND id = $2 FOR SHARE`
	var user struct {
		Role       domain.UserRole `db:"role"`
		EmployeeID *int64          `db:"employee_id"`
	}
	if err := tx.GetContext(ctx, &user, findUser, companyID, userID); err != nil {
		return mapPgError(fmt.Errorf("lock access log user: %w", err))
	}
	if hasClaims && user.Role != claims.Role {
		return domain.ErrForbidden
	}
	var manager *int64
	switch user.Role {
	case domain.RoleOwner:
	case domain.RoleManager:
		if user.EmployeeID == nil || (hasClaims && (claims.EmployeeID == nil || *user.EmployeeID != *claims.EmployeeID)) {
			return domain.ErrForbidden
		}
		manager = user.EmployeeID
	default:
		return domain.ErrForbidden
	}
	if err := lockChatAccount(ctx, tx, companyID, chatID, manager); err != nil {
		return err
	}

	const record = `
		INSERT INTO access_logs (company_id, user_id, chat_id, action)
		VALUES ($1, $2, $3, 'read_messages')
		RETURNING id
	`
	var id int64
	if err := tx.GetContext(ctx, &id, record, companyID, userID, chatID); err != nil {
		return mapPgError(fmt.Errorf("write message access log: %w", err))
	}
	if err := tx.Commit(); err != nil {
		return mapPgError(fmt.Errorf("commit access log transaction: %w", err))
	}
	return nil
}
