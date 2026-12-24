package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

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

// FindNamesInText returns the distinct contact names and usernames (2+ characters) that occur in text
// as substrings, and words of names (3+ characters with a letter) that occur in text as whole words.
// Matching is case-sensitive; the result is sorted.
//
// The result must only be used to hide names from the external LLM provider and must never be
// returned to a user: it is limited by company but intentionally NOT by the manager's employee.
// After an account is reassigned, its contacts are no longer visible to the previous manager, yet
// their names may remain in the client-side assistant history and still have to be hidden.
func (s *ContactStorage) FindNamesInText(ctx context.Context, companyID int64, text string) ([]string, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company id must be positive", domain.ErrValidation)
	}
	if _, err := domain.ManagerEmployee(ctx, companyID); err != nil {
		return nil, err
	}
	names := make([]string, 0)
	if text == "" {
		return names, nil
	}
	rows, err := s.db.QueryxContext(ctx, `SELECT DISTINCT name, username FROM contacts WHERE company_id = $1`, companyID)
	if err != nil {
		return nil, fmt.Errorf("find contact names in text: %w", err)
	}
	defer rows.Close()

	textWords := make(map[string]struct{})
	for _, word := range splitNameWords(text) {
		textWords[word] = struct{}{}
	}
	// Only matches are kept, so memory is bounded by the text and not by the number of contacts.
	found := make(map[string]struct{})
	for rows.Next() {
		var name, username string
		if err := rows.Scan(&name, &username); err != nil {
			return nil, fmt.Errorf("scan contact name: %w", err)
		}
		for _, match := range matchContactNames(text, textWords, name, username) {
			found[match] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read contact names: %w", err)
	}
	for name := range found {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

// matchContactNames returns the parts of one contact's name and username that occur in text.
// textWords is the set of splitNameWords(text). The result may contain duplicates.
func matchContactNames(text string, textWords map[string]struct{}, name, username string) []string {
	var matches []string
	// Tools show names with collapsed whitespace, so that form is searched for as well.
	for _, value := range []string{strings.TrimSpace(name), strings.Join(strings.Fields(name), " "), strings.TrimSpace(username)} {
		if utf8.RuneCountInString(value) >= 2 && strings.Contains(text, value) {
			matches = append(matches, value)
		}
	}
	for _, word := range splitNameWords(name) {
		if _, ok := textWords[word]; ok && utf8.RuneCountInString(word) >= 3 && strings.ContainsFunc(word, unicode.IsLetter) {
			matches = append(matches, word)
		}
	}
	return matches
}

// splitNameWords must split like wordRune in internal/ai: a narrower rule here would leave names
// that the pseudonymiser could have hidden.
func splitNameWords(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsNumber(r) && r != '_'
	})
}
