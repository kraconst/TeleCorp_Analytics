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

type CompanyStorage struct {
	db *sqlx.DB
}

func NewCompanyStorage(db *sqlx.DB) *CompanyStorage {
	return &CompanyStorage{db: db}
}

func (s *CompanyStorage) Create(ctx context.Context, comp domain.Company) (int64, error) {
	query := `
		INSERT INTO companies (name, timezone, no_reply_threshold, created_at)
		VALUES ($1, $2, $3, $4)
		RETURNING id
	`
	createdAt := comp.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	tz := comp.Timezone
	if tz == "" {
		tz = "Europe/Moscow"
	}
	threshold := int64(comp.NoReplyThreshold)
	if threshold == 0 {
		threshold = int64(domain.DefaultNoReplyThreshold)
	}

	var id int64
	err := s.db.QueryRowContext(ctx, query, comp.Name, tz, threshold, createdAt).Scan(&id)
	if err != nil {
		return 0, mapPgError(fmt.Errorf("insert company: %w", err))
	}
	return id, nil
}

func (s *CompanyStorage) GetByID(ctx context.Context, id int64) (*domain.Company, error) {
	query := `
		SELECT id, name, timezone, no_reply_threshold, max_tags_per_company, max_tags_per_chat, created_at
		FROM companies
		WHERE id = $1
	`
	var comp domain.Company
	err := s.db.GetContext(ctx, &comp, query, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("select company by id: %w", err)
	}
	return &comp, nil
}

// Update partially updates company settings and returns the updated record.
func (s *CompanyStorage) Update(ctx context.Context, id int64, patch domain.CompanyPatch) (*domain.Company, error) {
	setClauses := make([]string, 0, 5)
	args := make([]any, 0, 6)

	if patch.Name != nil {
		args = append(args, *patch.Name)
		setClauses = append(setClauses, fmt.Sprintf("name = $%d", len(args)))
	}
	if patch.Timezone != nil {
		args = append(args, *patch.Timezone)
		setClauses = append(setClauses, fmt.Sprintf("timezone = $%d", len(args)))
	}
	if patch.NoReplyThreshold != nil {
		args = append(args, int64(*patch.NoReplyThreshold))
		setClauses = append(setClauses, fmt.Sprintf("no_reply_threshold = $%d", len(args)))
	}
	if patch.MaxTagsPerCompany != nil {
		args = append(args, *patch.MaxTagsPerCompany)
		setClauses = append(setClauses, fmt.Sprintf("max_tags_per_company = $%d", len(args)))
	}
	if patch.MaxTagsPerChat != nil {
		args = append(args, *patch.MaxTagsPerChat)
		setClauses = append(setClauses, fmt.Sprintf("max_tags_per_chat = $%d", len(args)))
	}
	if len(setClauses) == 0 {
		return nil, fmt.Errorf("%w: at least one field must be provided", domain.ErrValidation)
	}

	args = append(args, id)
	query := fmt.Sprintf(`
		UPDATE companies
		SET %s
		WHERE id = $%d
		RETURNING id, name, timezone, no_reply_threshold, max_tags_per_company, max_tags_per_chat, created_at
	`, strings.Join(setClauses, ", "), len(args))

	var comp domain.Company
	if err := s.db.GetContext(ctx, &comp, query, args...); err != nil {
		return nil, mapPgError(fmt.Errorf("update company: %w", err))
	}
	return &comp, nil
}
