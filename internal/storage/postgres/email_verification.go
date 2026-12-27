package postgres

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

const (
	emailAttemptLimit = 5
	inviteCooldown    = time.Minute
)

const emailRegistrationColumns = `key_hash, email, code_mac, company_name, owner_name, timezone,
	password_hash, no_reply_threshold, expires_at, resend_at, session_expires_at, attempts, consumed_at`

const emailInvitationColumns = `key_hash, email, company_id, employee_id, expires_at, sent_at, consumed_at`

// CreateEmailRegistration records a pending signup without creating a company or user.
func (s *UserStorage) CreateEmailRegistration(ctx context.Context, registration domain.EmailRegistration, now time.Time) error {
	if err := s.pruneExpiredEmailRegistrations(ctx, now); err != nil {
		return err
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return authStorageError("begin email registration", err)
	}
	defer tx.Rollback()

	if err := reserveEmailDelivery(ctx, tx, registration.Email, now, registration.ResendAt); err != nil {
		return err
	}
	const query = `INSERT INTO email_registrations (` + emailRegistrationColumns + `)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 0, NULL)`
	_, err = tx.ExecContext(ctx, query, registration.KeyHash, registration.Email, registration.CodeMAC,
		registration.CompanyName, registration.OwnerName, registration.Timezone, registration.PasswordHash,
		int64(registration.NoReplyThreshold), registration.ExpiresAt, registration.ResendAt, registration.SessionExpiresAt)
	if err != nil {
		return authStorageError("insert pending email registration", err)
	}
	return commitEmailChange(tx, "commit pending email registration")
}

// ReissueEmailRegistration rotates the code, optionally correcting the address in the same session.
func (s *UserStorage) ReissueEmailRegistration(ctx context.Context, keyHash, email, codeMAC string, now, expiresAt, resendAt time.Time) (domain.EmailRegistration, error) {
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return domain.EmailRegistration{}, authStorageError("begin email code reissue", err)
	}
	defer tx.Rollback()

	registration, err := lockEmailRegistration(ctx, tx, keyHash)
	if err != nil {
		return domain.EmailRegistration{}, err
	}
	if registration.ConsumedAt != nil || !registration.SessionExpiresAt.After(now) {
		return domain.EmailRegistration{}, domain.ErrEmailChallengeInvalid
	}
	if registration.ResendAt.After(now) {
		return domain.EmailRegistration{}, domain.ErrEmailRateLimited
	}
	if subtle.ConstantTimeCompare([]byte(codeMAC), []byte(registration.CodeMAC)) == 1 {
		return domain.EmailRegistration{}, fmt.Errorf("%w: replacement email code must be different", domain.ErrConflict)
	}
	if email == "" {
		email = registration.Email
	}
	if err := reserveEmailDelivery(ctx, tx, email, now, resendAt); err != nil {
		return domain.EmailRegistration{}, err
	}
	if expiresAt.After(registration.SessionExpiresAt) {
		expiresAt = registration.SessionExpiresAt
	}
	if resendAt.After(registration.SessionExpiresAt) {
		resendAt = registration.SessionExpiresAt
	}
	const query = `UPDATE email_registrations
		SET email = $2, code_mac = $3, expires_at = $4, resend_at = $5, attempts = 0
		WHERE key_hash = $1 RETURNING ` + emailRegistrationColumns
	if err := tx.GetContext(ctx, &registration, query, keyHash, email, codeMAC, expiresAt, resendAt); err != nil {
		return domain.EmailRegistration{}, authStorageError("replace email code", err)
	}
	if err := commitEmailChange(tx, "commit email code reissue"); err != nil {
		return domain.EmailRegistration{}, err
	}
	registration.CodeMAC = ""
	registration.PasswordHash = ""
	return registration, nil
}

// ConfirmEmailRegistration consumes a valid challenge and creates the owner in one transaction.
func (s *UserStorage) ConfirmEmailRegistration(ctx context.Context, keyHash, codeMAC string, now time.Time) (domain.Company, domain.User, error) {
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return domain.Company{}, domain.User{}, authStorageError("begin email confirmation", err)
	}
	defer tx.Rollback()

	registration, err := lockEmailRegistration(ctx, tx, keyHash)
	if err != nil {
		return domain.Company{}, domain.User{}, err
	}
	if registration.ConsumedAt != nil || !registration.ExpiresAt.After(now) || registration.Attempts >= emailAttemptLimit {
		return domain.Company{}, domain.User{}, domain.ErrEmailChallengeInvalid
	}
	if subtle.ConstantTimeCompare([]byte(codeMAC), []byte(registration.CodeMAC)) != 1 {
		if _, err := tx.ExecContext(ctx, `UPDATE email_registrations SET attempts = attempts + 1 WHERE key_hash = $1`, keyHash); err != nil {
			return domain.Company{}, domain.User{}, authStorageError("record incorrect email code", err)
		}
		if err := commitEmailChange(tx, "commit incorrect email code"); err != nil {
			return domain.Company{}, domain.User{}, err
		}
		return domain.Company{}, domain.User{}, domain.ErrEmailChallengeInvalid
	}

	company, user, err := registerTx(ctx, tx, domain.Company{
		Name: registration.CompanyName, Timezone: registration.Timezone,
		NoReplyThreshold: registration.NoReplyThreshold, CreatedAt: now.UTC(),
	}, domain.Employee{
		Name: registration.OwnerName, Position: "Владелец", IsActive: true,
	}, domain.User{
		Email: registration.Email, PasswordHash: registration.PasswordHash, CreatedAt: now.UTC(),
	})
	if err != nil {
		return domain.Company{}, domain.User{}, err
	}
	const consume = `UPDATE email_registrations
		SET consumed_at = $2, code_mac = '', password_hash = '' WHERE key_hash = $1`
	if _, err := tx.ExecContext(ctx, consume, keyHash, now); err != nil {
		return domain.Company{}, domain.User{}, authStorageError("consume email registration", err)
	}
	if err := commitEmailChange(tx, "commit confirmed email registration"); err != nil {
		return domain.Company{}, domain.User{}, err
	}
	return company, user, nil
}

// CreateEmailInvitation checks that the tenant employee can accept a new invitation.
func (s *UserStorage) CreateEmailInvitation(ctx context.Context, invitation domain.EmailInvitation) error {
	if err := s.pruneExpiredEmailInvitations(ctx, invitation.SentAt); err != nil {
		return err
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return authStorageError("begin email invitation", err)
	}
	defer tx.Rollback()

	if err := lockUnlinkedInvitationEmployee(ctx, tx, invitation.CompanyID, invitation.EmployeeID); err != nil {
		return err
	}
	const recentInvite = `SELECT EXISTS (SELECT 1 FROM email_invitations
		WHERE company_id = $1 AND employee_id = $2 AND sent_at > $3)`
	var recent bool
	if err := tx.GetContext(ctx, &recent, recentInvite, invitation.CompanyID, invitation.EmployeeID, invitation.SentAt.Add(-inviteCooldown)); err != nil {
		return authStorageError("check employee invitation cooldown", err)
	}
	if recent {
		return domain.ErrEmailRateLimited
	}
	// Do not replace a working link with one that cannot be accepted.
	// Only check this company's logins, never disclose membership elsewhere.
	const occupiedEmail = `SELECT EXISTS (SELECT 1 FROM users
		WHERE company_id = $1 AND LOWER(email) = LOWER($2))`
	var occupied bool
	if err := tx.GetContext(ctx, &occupied, occupiedEmail, invitation.CompanyID, invitation.Email); err != nil {
		return authStorageError("check employee invitation email", err)
	}
	if occupied {
		return fmt.Errorf("%w: email already in use", domain.ErrConflict)
	}
	if err := reserveEmailDelivery(ctx, tx, invitation.Email, invitation.SentAt, invitation.SentAt.Add(inviteCooldown)); err != nil {
		return err
	}
	const revoke = `UPDATE email_invitations SET consumed_at = $3
		WHERE company_id = $1 AND employee_id = $2 AND consumed_at IS NULL AND expires_at > $3`
	if _, err := tx.ExecContext(ctx, revoke, invitation.CompanyID, invitation.EmployeeID, invitation.SentAt); err != nil {
		return authStorageError("revoke earlier employee invitation", err)
	}
	const insert = `INSERT INTO email_invitations (` + emailInvitationColumns + `)
		VALUES ($1, $2, $3, $4, $5, $6, NULL)`
	if _, err := tx.ExecContext(ctx, insert, invitation.KeyHash, invitation.Email, invitation.CompanyID,
		invitation.EmployeeID, invitation.ExpiresAt, invitation.SentAt); err != nil {
		return authStorageError("insert email invitation", err)
	}
	return commitEmailChange(tx, "commit email invitation")
}

// AcceptEmailInvitation consumes the invitation and creates the manager atomically.
func (s *UserStorage) AcceptEmailInvitation(ctx context.Context, keyHash, passwordHash string, now time.Time) (domain.User, error) {
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return domain.User{}, authStorageError("begin invitation acceptance", err)
	}
	defer tx.Rollback()

	const selectInvitation = `SELECT ` + emailInvitationColumns + ` FROM email_invitations WHERE key_hash = $1`
	var invitation domain.EmailInvitation
	if err := tx.GetContext(ctx, &invitation, selectInvitation, keyHash); err != nil {
		return domain.User{}, emailChallengeReadError("read email invitation", err)
	}
	if invitation.ConsumedAt != nil || !invitation.ExpiresAt.After(now) {
		return domain.User{}, domain.ErrEmailChallengeInvalid
	}
	// Use the same lock order as issuance, which replaces prior invitations for the employee.
	if err := lockUnlinkedInvitationEmployee(ctx, tx, invitation.CompanyID, invitation.EmployeeID); err != nil {
		if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrValidation) || errors.Is(err, domain.ErrConflict) {
			return domain.User{}, domain.ErrEmailChallengeInvalid
		}
		return domain.User{}, err
	}
	if err := tx.GetContext(ctx, &invitation, selectInvitation+` FOR UPDATE`, keyHash); err != nil {
		return domain.User{}, emailChallengeReadError("lock email invitation", err)
	}
	if invitation.ConsumedAt != nil || !invitation.ExpiresAt.After(now) {
		return domain.User{}, domain.ErrEmailChallengeInvalid
	}
	manager, err := insertManager(ctx, tx, domain.User{
		CompanyID: invitation.CompanyID, EmployeeID: &invitation.EmployeeID,
		Email: invitation.Email, PasswordHash: passwordHash, CreatedAt: now.UTC(),
	})
	if err != nil {
		return domain.User{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE email_invitations SET consumed_at = $2 WHERE key_hash = $1`, keyHash, now); err != nil {
		return domain.User{}, authStorageError("consume email invitation", err)
	}
	if err := commitEmailChange(tx, "commit accepted email invitation"); err != nil {
		return domain.User{}, err
	}
	return manager, nil
}

func lockEmailRegistration(ctx context.Context, tx *sqlx.Tx, keyHash string) (domain.EmailRegistration, error) {
	const query = `SELECT ` + emailRegistrationColumns + ` FROM email_registrations WHERE key_hash = $1 FOR UPDATE`
	var registration domain.EmailRegistration
	if err := tx.GetContext(ctx, &registration, query, keyHash); err != nil {
		return domain.EmailRegistration{}, emailChallengeReadError("lock email registration", err)
	}
	return registration, nil
}

func lockUnlinkedInvitationEmployee(ctx context.Context, tx *sqlx.Tx, companyID, employeeID int64) error {
	const lock = `SELECT is_active FROM employees WHERE company_id = $1 AND id = $2 FOR UPDATE`
	var active bool
	if err := tx.GetContext(ctx, &active, lock, companyID, employeeID); err != nil {
		return authStorageError("lock employee for email invitation", err)
	}
	if !active {
		return fmt.Errorf("%w: employee is inactive", domain.ErrValidation)
	}
	const query = `SELECT EXISTS (SELECT 1 FROM users WHERE company_id = $1 AND employee_id = $2)`
	var linked bool
	if err := tx.GetContext(ctx, &linked, query, companyID, employeeID); err != nil {
		return authStorageError("check employee login link", err)
	}
	if linked {
		return fmt.Errorf("%w: employee is already linked to a user", domain.ErrConflict)
	}
	return nil
}

func reserveEmailDelivery(ctx context.Context, tx *sqlx.Tx, email string, now, resendAt time.Time) error {
	hash := sha256.Sum256([]byte(email))
	const query = `INSERT INTO email_delivery_limits (recipient_hash, resend_at) VALUES ($1, $3)
		ON CONFLICT (recipient_hash) DO UPDATE SET resend_at = excluded.resend_at
		WHERE email_delivery_limits.resend_at <= $2 RETURNING resend_at`
	var saved time.Time
	if err := tx.GetContext(ctx, &saved, query, hex.EncodeToString(hash[:]), now, resendAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrEmailRateLimited
		}
		return authStorageError("reserve email delivery", err)
	}
	return nil
}

// Cleanup runs before delivery transactions to avoid holding unrelated row locks while reserving a recipient.
func (s *UserStorage) pruneExpiredEmailRegistrations(ctx context.Context, now time.Time) error {
	const query = `DELETE FROM email_registrations WHERE key_hash IN (
		SELECT key_hash FROM email_registrations WHERE session_expires_at <= $1
		ORDER BY session_expires_at LIMIT 100 FOR UPDATE SKIP LOCKED
	)`
	if _, err := s.db.ExecContext(ctx, query, now); err != nil {
		return authStorageError("prune expired email registrations", err)
	}
	return s.pruneExpiredDeliveryLimits(ctx, now)
}

func (s *UserStorage) pruneExpiredEmailInvitations(ctx context.Context, now time.Time) error {
	const query = `DELETE FROM email_invitations WHERE key_hash IN (
		SELECT key_hash FROM email_invitations WHERE expires_at <= $1 AND sent_at <= $2
		ORDER BY expires_at LIMIT 100 FOR UPDATE SKIP LOCKED
	)`
	if _, err := s.db.ExecContext(ctx, query, now, now.Add(-inviteCooldown)); err != nil {
		return authStorageError("prune expired email invitations", err)
	}
	return s.pruneExpiredDeliveryLimits(ctx, now)
}

func (s *UserStorage) pruneExpiredDeliveryLimits(ctx context.Context, now time.Time) error {
	const query = `DELETE FROM email_delivery_limits WHERE recipient_hash IN (
		SELECT recipient_hash FROM email_delivery_limits WHERE resend_at <= $1
		ORDER BY resend_at LIMIT 100 FOR UPDATE SKIP LOCKED
	)`
	if _, err := s.db.ExecContext(ctx, query, now); err != nil {
		return authStorageError("prune expired email delivery limits", err)
	}
	return nil
}

func emailChallengeReadError(operation string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ErrEmailChallengeInvalid
	}
	return authStorageError(operation, err)
}

func commitEmailChange(tx *sqlx.Tx, operation string) error {
	if err := tx.Commit(); err != nil {
		return authStorageError(operation, err)
	}
	return nil
}
