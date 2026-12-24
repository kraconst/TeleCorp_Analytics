package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

// token_hash is left out on purpose: no caller needs to read it back.
const apiTokenColumns = "id, company_id, user_id, name, expires_at, last_used_at, revoked_at, created_at"

type APITokenStorage struct {
	db *sqlx.DB
}

func NewAPITokenStorage(db *sqlx.DB) *APITokenStorage {
	return &APITokenStorage{db: db}
}

// CreateWithinLimit inserts the token unless its user already has maxActive
// active tokens, which yields domain.ErrConflict. The user row stays locked until
// commit, so concurrent calls cannot exceed the limit together. On success the
// token receives its ID and the CreatedAt set by the database.
func (s *APITokenStorage) CreateWithinLimit(ctx context.Context, token *domain.APIToken, maxActive int) error {
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return apiTokenStorageError("begin API token creation", err)
	}
	defer tx.Rollback()

	const lockUser = `SELECT id FROM users WHERE company_id = $1 AND id = $2 FOR UPDATE`
	var userID int64
	if err := tx.GetContext(ctx, &userID, lockUser, token.CompanyID, token.UserID); err != nil {
		return apiTokenStorageError("lock API token user", err)
	}
	const countActive = `
		SELECT COUNT(*)
		FROM api_tokens
		WHERE company_id = $1 AND user_id = $2 AND revoked_at IS NULL AND expires_at > NOW()
	`
	var active int
	if err := tx.GetContext(ctx, &active, countActive, token.CompanyID, token.UserID); err != nil {
		return apiTokenStorageError("count active API tokens", err)
	}
	if active >= maxActive {
		return fmt.Errorf("%w: active API token limit reached", domain.ErrConflict)
	}

	const insert = `
		INSERT INTO api_tokens (company_id, user_id, name, token_hash, expires_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, created_at
	`
	var created domain.APIToken
	if err := tx.GetContext(ctx, &created, insert, token.CompanyID, token.UserID, token.Name, token.TokenHash, token.ExpiresAt); err != nil {
		return apiTokenStorageError("insert API token", err)
	}
	if err := tx.Commit(); err != nil {
		return apiTokenStorageError("commit API token creation", err)
	}
	token.ID = created.ID
	token.CreatedAt = created.CreatedAt
	return nil
}

// ListByCompany returns token metadata, newest first, without TokenHash. A nil
// userID selects the tokens of the whole company.
func (s *APITokenStorage) ListByCompany(ctx context.Context, companyID int64, userID *int64) ([]domain.APIToken, error) {
	const query = `
		SELECT ` + apiTokenColumns + `
		FROM api_tokens
		WHERE company_id = $1 AND ($2::bigint IS NULL OR user_id = $2::bigint)
		ORDER BY created_at DESC, id DESC
	`
	tokens := make([]domain.APIToken, 0)
	if err := s.db.SelectContext(ctx, &tokens, query, companyID, userID); err != nil {
		return nil, apiTokenStorageError("list API tokens", err)
	}
	return tokens, nil
}

// Revoke is idempotent: revoking again succeeds and keeps the first revoked_at.
// A non-nil userID restricts it to tokens of that user. A missing or inaccessible
// token yields domain.ErrNotFound.
func (s *APITokenStorage) Revoke(ctx context.Context, companyID, tokenID int64, userID *int64) error {
	const query = `
		UPDATE api_tokens
		SET revoked_at = COALESCE(revoked_at, NOW())
		WHERE company_id = $1 AND id = $2 AND ($3::bigint IS NULL OR user_id = $3::bigint)
		RETURNING id
	`
	var revokedID int64
	if err := s.db.GetContext(ctx, &revokedID, query, companyID, tokenID, userID); err != nil {
		return apiTokenStorageError("revoke API token", err)
	}
	return nil
}

// GetIdentityByHash returns the token with its user's current data, also when the
// token is expired or revoked or the user has moved to another company: the caller
// decides on access. There is no company argument because the hash is all an
// unauthenticated request has.
func (s *APITokenStorage) GetIdentityByHash(ctx context.Context, tokenHash string) (*domain.APITokenIdentity, error) {
	const query = `
		SELECT t.id AS token_id, t.company_id, t.user_id, t.expires_at, t.revoked_at, t.last_used_at,
		       u.company_id AS user_company_id, u.role, u.employee_id, e.is_active AS employee_active
		FROM api_tokens t
		JOIN users u ON u.id = t.user_id
		LEFT JOIN employees e ON e.id = u.employee_id AND e.company_id = u.company_id
		WHERE t.token_hash = $1
	`
	var identity domain.APITokenIdentity
	if err := s.db.GetContext(ctx, &identity, query, tokenHash); err != nil {
		return nil, apiTokenStorageError("select API token identity", err)
	}
	return &identity, nil
}

// TouchLastUsed sets last_used_at at most once a minute per token. It returns nil
// when nothing was updated: the token was touched recently or does not exist.
func (s *APITokenStorage) TouchLastUsed(ctx context.Context, companyID, tokenID int64) error {
	const query = `
		UPDATE api_tokens
		SET last_used_at = NOW()
		WHERE company_id = $1 AND id = $2
		  AND (last_used_at IS NULL OR last_used_at <= NOW() - INTERVAL '1 minute')
	`
	if _, err := s.db.ExecContext(ctx, query, companyID, tokenID); err != nil {
		return apiTokenStorageError("touch API token", err)
	}
	return nil
}

// apiTokenStorageError drops database diagnostics, as authStorageError does: for a
// duplicate token_hash they contain the hash itself.
func apiTokenStorageError(operation string, err error) error {
	if errors.Is(mapPgError(err), domain.ErrConflict) {
		return fmt.Errorf("%w: API token already exists", domain.ErrConflict)
	}
	return authStorageError(operation, err)
}
