package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

// Values of access_logs.action. A read made through an access source is stored
// as "<source>:<action>", see accessLogAction.
const (
	actionReadMessages   = "read_messages"
	actionSearchMessages = "search_messages"
)

type AccessLogStorage struct {
	db *sqlx.DB
}

func NewAccessLogStorage(db *sqlx.DB) *AccessLogStorage {
	return &AccessLogStorage{db: db}
}

// accessLogAction returns the action to log, prefixed with the access source when
// ctx carries one. Only known sources are accepted, so an arbitrary string never
// reaches the log. An MCP read must also carry the API token it was made with.
func accessLogAction(ctx context.Context, action string) (string, error) {
	source, ok := domain.AccessSourceFrom(ctx)
	if !ok {
		return action, nil
	}
	switch source {
	case domain.AccessSourceAssistant:
		return string(source) + ":" + action, nil
	case domain.AccessSourceMCP:
		if _, ok := domain.APITokenIDFrom(ctx); !ok {
			return "", fmt.Errorf("%w: MCP access without an API token", domain.ErrValidation)
		}
		return string(source) + ":" + action, nil
	default:
		return "", fmt.Errorf("%w: unknown access source", domain.ErrValidation)
	}
}

// accessLogTokenID returns the API token id from ctx, or nil to store NULL.
func accessLogTokenID(ctx context.Context) *int64 {
	id, ok := domain.APITokenIDFrom(ctx)
	if !ok {
		return nil
	}
	return &id
}

// RecordMessageRead rechecks user and account ownership before recording the read.
// The entry names the access source and API token from ctx, if any.
func (s *AccessLogStorage) RecordMessageRead(ctx context.Context, companyID, userID, chatID int64) error {
	if companyID <= 0 || userID <= 0 || chatID <= 0 {
		return fmt.Errorf("%w: invalid access log identifiers", domain.ErrValidation)
	}
	action, err := accessLogAction(ctx, actionReadMessages)
	if err != nil {
		return err
	}
	return s.withAccessLogUser(ctx, companyID, userID, func(tx *sqlx.Tx, manager *int64) error {
		if err := lockChatAccount(ctx, tx, companyID, chatID, manager); err != nil {
			return err
		}
		const record = `
			INSERT INTO access_logs (company_id, user_id, chat_id, action, api_token_id)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id
		`
		var id int64
		if err := tx.GetContext(ctx, &id, record, companyID, userID, chatID, action, accessLogTokenID(ctx)); err != nil {
			return mapPgError(fmt.Errorf("write message access log: %w", err))
		}
		return nil
	})
}

// RecordMessageSearch records that the user received messages of the given chats
// in search results: one 'search_messages' entry per distinct chat, in ascending
// chat id order. User and account ownership are rechecked as in
// RecordMessageRead, and the entries are written all together or not at all. An
// empty list returns nil without a query. The entries name the access source and
// API token from ctx, if any.
func (s *AccessLogStorage) RecordMessageSearch(ctx context.Context, companyID, userID int64, chatIDs []int64) error {
	if companyID <= 0 || userID <= 0 {
		return fmt.Errorf("%w: invalid access log identifiers", domain.ErrValidation)
	}
	for _, chatID := range chatIDs {
		if chatID <= 0 {
			return fmt.Errorf("%w: invalid access log identifiers", domain.ErrValidation)
		}
	}
	action, err := accessLogAction(ctx, actionSearchMessages)
	if err != nil {
		return err
	}
	if len(chatIDs) == 0 {
		return nil
	}
	chats := slices.Clone(chatIDs)
	slices.Sort(chats)
	chats = slices.Compact(chats)

	return s.withAccessLogUser(ctx, companyID, userID, func(tx *sqlx.Tx, manager *int64) error {
		if err := lockChatAccounts(ctx, tx, companyID, chats, manager); err != nil {
			return err
		}
		const record = `
			INSERT INTO access_logs (company_id, user_id, chat_id, action, api_token_id)
			SELECT $1::bigint, $2::bigint, searched.chat_id, $4::text, $5::bigint
			FROM unnest($3::bigint[]) AS searched(chat_id)
			ORDER BY searched.chat_id
		`
		if _, err := tx.ExecContext(ctx, record, companyID, userID, chats, action, accessLogTokenID(ctx)); err != nil {
			return mapPgError(fmt.Errorf("write message search access log: %w", err))
		}
		return nil
	})
}

// withAccessLogUser runs execute in a transaction that holds the user row, so
// the role and employee link checked here stay valid until commit. Claims, when
// present, must match the user. execute receives the employee id of a manager or
// nil for an owner.
func (s *AccessLogStorage) withAccessLogUser(ctx context.Context, companyID, userID int64, execute func(tx *sqlx.Tx, manager *int64) error) error {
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
	if err := execute(tx, manager); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return mapPgError(fmt.Errorf("commit access log transaction: %w", err))
	}
	return nil
}

// lockChatAccounts is lockChatAccount for several distinct chats: one query
// locks their accounts in account id order. A chat that is missing or belongs to
// another company yields domain.ErrNotFound; for a manager, an account assigned
// to someone else or an inactive employee yields domain.ErrForbidden.
func lockChatAccounts(ctx context.Context, tx *sqlx.Tx, companyID int64, chatIDs []int64, managerEmployeeID *int64) error {
	const query = `
		SELECT a.employee_id
		FROM chats c
		JOIN accounts a ON a.id = c.account_id
		WHERE a.company_id = $1 AND c.id = ANY($2::bigint[])
		ORDER BY a.id, c.id
		FOR SHARE OF a
	`
	assignedEmployeeIDs := make([]int64, 0, len(chatIDs))
	if err := tx.SelectContext(ctx, &assignedEmployeeIDs, query, companyID, chatIDs); err != nil {
		return mapPgError(fmt.Errorf("lock chat accounts: %w", err))
	}
	if len(assignedEmployeeIDs) != len(chatIDs) {
		return domain.ErrNotFound
	}
	if managerEmployeeID == nil {
		return nil
	}
	for _, assigned := range assignedEmployeeIDs {
		if assigned != *managerEmployeeID {
			return domain.ErrForbidden
		}
	}
	active, err := lockEmployeeActivity(ctx, tx, companyID, *managerEmployeeID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.ErrForbidden
	}
	if err != nil {
		return err
	}
	if !active {
		return domain.ErrForbidden
	}
	return nil
}
