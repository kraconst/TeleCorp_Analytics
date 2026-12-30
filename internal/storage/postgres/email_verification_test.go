package postgres_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func TestEmailRegistrationConfirmationPostgres(t *testing.T) {
	ctx, db := newEmailVerificationTestDB(t)
	repo := postgres.NewUserStorage(db)
	now := time.Now().UTC().Truncate(time.Second)
	registration := testEmailRegistration("start", "first@example.test", now)
	if err := repo.CreateEmailRegistration(ctx, registration, now); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetByEmail(ctx, registration.Email); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("pending email became a login: %v", err)
	}
	duplicate := testEmailRegistration("duplicate", registration.Email, now)
	if err := repo.CreateEmailRegistration(ctx, duplicate, now); !errors.Is(err, domain.ErrEmailRateLimited) {
		t.Fatalf("recipient cooldown: %v", err)
	}
	if _, err := repo.ReissueEmailRegistration(ctx, registration.KeyHash, "corrected@example.test", emailTestDigest("new-code"),
		now.Add(59*time.Second), now.Add(11*time.Minute), now.Add(2*time.Minute)); !errors.Is(err, domain.ErrEmailRateLimited) {
		t.Fatalf("session cooldown on correction: %v", err)
	}
	for range 5 {
		if _, _, err := repo.ConfirmEmailRegistration(ctx, registration.KeyHash, emailTestDigest("wrong-code"), now); !errors.Is(err, domain.ErrEmailChallengeInvalid) {
			t.Fatalf("wrong code: %v", err)
		}
	}
	if _, _, err := repo.ConfirmEmailRegistration(ctx, registration.KeyHash, registration.CodeMAC, now); !errors.Is(err, domain.ErrEmailChallengeInvalid) {
		t.Fatalf("correct code accepted after five failures: %v", err)
	}
	resendTime := now.Add(time.Minute)
	if _, err := repo.ReissueEmailRegistration(ctx, registration.KeyHash, "", registration.CodeMAC, resendTime,
		resendTime.Add(10*time.Minute), resendTime.Add(time.Minute)); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("reissue must replace current code: %v", err)
	}
	newCode := emailTestDigest("new-code")
	corrected, err := repo.ReissueEmailRegistration(ctx, registration.KeyHash, "corrected@example.test", newCode, resendTime,
		resendTime.Add(10*time.Minute), resendTime.Add(time.Minute))
	if err != nil || corrected.Attempts != 0 || corrected.Email != "corrected@example.test" || corrected.CodeMAC != "" || corrected.PasswordHash != "" {
		t.Fatalf("reissue result is invalid: %v", err)
	}
	if _, _, err := repo.ConfirmEmailRegistration(ctx, registration.KeyHash, registration.CodeMAC, resendTime); !errors.Is(err, domain.ErrEmailChallengeInvalid) {
		t.Fatalf("old code was not invalidated: %v", err)
	}
	company, owner, err := repo.ConfirmEmailRegistration(ctx, registration.KeyHash, newCode, resendTime)
	if err != nil || company.Name != registration.CompanyName || owner.CompanyID != company.ID ||
		owner.Role != domain.RoleOwner || owner.Email != corrected.Email || owner.PasswordHash != "" {
		t.Fatalf("registration confirmation: %v", err)
	}
	if _, _, err := repo.ConfirmEmailRegistration(ctx, registration.KeyHash, newCode, resendTime); !errors.Is(err, domain.ErrEmailChallengeInvalid) {
		t.Fatalf("second consumption: %v", err)
	}
	var cleared bool
	if err := db.GetContext(ctx, &cleared, `SELECT consumed_at IS NOT NULL AND code_mac = '' AND password_hash = ''
		FROM email_registrations WHERE key_hash = $1`, registration.KeyHash); err != nil || !cleared {
		t.Fatalf("consumed challenge retained secrets: %v", err)
	}
	if _, err := repo.GetByEmail(ctx, registration.Email); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("previous email became a login: %v", err)
	}

	duplicateEmail := testEmailRegistration("owner-already-exists", owner.Email, resendTime.Add(time.Minute))
	if err := repo.CreateEmailRegistration(ctx, duplicateEmail, resendTime.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.ConfirmEmailRegistration(ctx, duplicateEmail.KeyHash, duplicateEmail.CodeMAC, resendTime.Add(time.Minute)); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("confirmation conflicts with existing user: %v", err)
	}
	var companies int
	if err := db.GetContext(ctx, &companies, `SELECT COUNT(*) FROM companies`); err != nil || companies != 1 {
		t.Fatalf("duplicate user's company was not rolled back: %d %v", companies, err)
	}
}

func TestEmailRegistrationExpiryAndResendPostgres(t *testing.T) {
	ctx, db := newEmailVerificationTestDB(t)
	repo := postgres.NewUserStorage(db)
	now := time.Now().UTC().Truncate(time.Second)
	registration := testEmailRegistration("expiry", "expiry@example.test", now)
	if err := repo.CreateEmailRegistration(ctx, registration, now); err != nil {
		t.Fatal(err)
	}
	expiry := now.Add(10 * time.Minute)
	if _, _, err := repo.ConfirmEmailRegistration(ctx, registration.KeyHash, registration.CodeMAC, expiry); !errors.Is(err, domain.ErrEmailChallengeInvalid) {
		t.Fatalf("code at the ten-minute boundary: %v", err)
	}
	replacement := emailTestDigest("after-expiry")
	next, err := repo.ReissueEmailRegistration(ctx, registration.KeyHash, "", replacement, expiry,
		expiry.Add(10*time.Minute), expiry.Add(time.Minute))
	if err != nil || !next.ExpiresAt.Equal(expiry.Add(10*time.Minute)) {
		t.Fatalf("resend after expiry: %v, expires at %v", err, next.ExpiresAt)
	}
	if _, owner, err := repo.ConfirmEmailRegistration(ctx, registration.KeyHash, replacement, next.ExpiresAt.Add(-time.Second)); err != nil || owner.Email != registration.Email {
		t.Fatalf("replacement code before expiry: %v", err)
	}
}

func TestConcurrentEmailRegistrationPostgres(t *testing.T) {
	ctx, db := newEmailVerificationTestDB(t)
	repo := postgres.NewUserStorage(db)
	now := time.Now().UTC().Truncate(time.Second)
	registrations := []domain.EmailRegistration{
		testEmailRegistration("concurrent-first", "shared@example.test", now),
		testEmailRegistration("concurrent-second", "shared@example.test", now),
	}
	var wg sync.WaitGroup
	type attemptedRegistration struct {
		registration domain.EmailRegistration
		err          error
	}
	started := make(chan attemptedRegistration, len(registrations))
	for _, registration := range registrations {
		wg.Go(func() {
			started <- attemptedRegistration{registration, repo.CreateEmailRegistration(ctx, registration, now)}
		})
	}
	wg.Wait()
	close(started)
	var saved domain.EmailRegistration
	var accepted, throttled int
	for attempt := range started {
		switch {
		case attempt.err == nil:
			saved = attempt.registration
			accepted++
		case errors.Is(attempt.err, domain.ErrEmailRateLimited):
			throttled++
		default:
			t.Fatalf("concurrent registration: %v", attempt.err)
		}
	}
	if accepted != 1 || throttled != 1 {
		t.Fatalf("same recipient had %d registrations and %d rejections", accepted, throttled)
	}
	assertSingleEmailConsumption(t, domain.ErrEmailChallengeInvalid, func() error {
		_, _, err := repo.ConfirmEmailRegistration(ctx, saved.KeyHash, saved.CodeMAC, now)
		return err
	})
}

func TestEmailInvitationIsScopedAndSingleUsePostgres(t *testing.T) {
	ctx, db := newEmailVerificationTestDB(t)
	repo := postgres.NewUserStorage(db)
	employees := postgres.NewEmployeeStorage(db)
	now := time.Now().UTC().Truncate(time.Second)
	companyID := createInvitationTestCompany(t, ctx, repo, "inviting-owner@example.test")
	otherCompanyID := createInvitationTestCompany(t, ctx, repo, "other-company-owner@example.test")
	employeeID, err := employees.Create(ctx, domain.Employee{CompanyID: companyID, Name: "Employee", IsActive: true})
	if err != nil {
		t.Fatal(err)
	}
	invitation := domain.EmailInvitation{
		KeyHash: emailTestDigest("initial-invitation"), Email: "manager@example.test", CompanyID: companyID,
		EmployeeID: employeeID, ExpiresAt: now.Add(24 * time.Hour), SentAt: now,
	}
	foreign := invitation
	foreign.CompanyID = otherCompanyID
	if err := repo.CreateEmailInvitation(ctx, foreign); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-company invitation: %v", err)
	}
	if err := repo.CreateEmailInvitation(ctx, invitation); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetByEmail(ctx, invitation.Email); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("invitation prematurely created login: %v", err)
	}
	reissued := invitation
	reissued.KeyHash = emailTestDigest("replacement-invitation")
	reissued.Email = "manager-next@example.test"
	reissued.SentAt = now.Add(59 * time.Second)
	if err := repo.CreateEmailInvitation(ctx, reissued); !errors.Is(err, domain.ErrEmailRateLimited) {
		t.Fatalf("employee cooldown on recipient change: %v", err)
	}
	reissued.SentAt = now.Add(time.Minute)
	if err := repo.CreateEmailInvitation(ctx, reissued); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AcceptEmailInvitation(ctx, invitation.KeyHash, "fixture-password-hash", reissued.SentAt); !errors.Is(err, domain.ErrEmailChallengeInvalid) {
		t.Fatalf("replaced invite was accepted: %v", err)
	}
	occupied := reissued
	occupied.KeyHash = emailTestDigest("occupied-email")
	occupied.Email = "Inviting-Owner@EXAMPLE.test"
	occupied.SentAt = reissued.SentAt.Add(time.Minute)
	if err := repo.CreateEmailInvitation(ctx, occupied); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("existing login invited for another employee: %v", err)
	}
	// The previous invitation must still be usable after the failed replacement.
	assertSingleEmailConsumption(t, domain.ErrEmailChallengeInvalid, func() error {
		_, err := repo.AcceptEmailInvitation(ctx, reissued.KeyHash, "fixture-password-hash", occupied.SentAt)
		return err
	})
	manager, err := repo.GetByEmail(ctx, reissued.Email)
	if err != nil || manager.CompanyID != companyID || manager.EmployeeID == nil || *manager.EmployeeID != employeeID || manager.Role != domain.RoleManager {
		t.Fatalf("confirmed invitation did not create scoped manager: %v", err)
	}
	reissued.KeyHash = emailTestDigest("already-linked-invitation")
	reissued.SentAt = reissued.SentAt.Add(time.Minute)
	if err := repo.CreateEmailInvitation(ctx, reissued); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("already linked employee invited: %v", err)
	}
}

func TestEmailInvitationExpiryPostgres(t *testing.T) {
	ctx, db := newEmailVerificationTestDB(t)
	repo := postgres.NewUserStorage(db)
	companyID := createInvitationTestCompany(t, ctx, repo, "owner@example.test")
	employeeID, err := postgres.NewEmployeeStorage(db).Create(ctx, domain.Employee{CompanyID: companyID, Name: "Employee", IsActive: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	invite := domain.EmailInvitation{
		KeyHash: emailTestDigest("expiry-invite"), Email: "employee@example.test", CompanyID: companyID,
		EmployeeID: employeeID, SentAt: now, ExpiresAt: now.Add(24 * time.Hour),
	}
	if err := repo.CreateEmailInvitation(ctx, invite); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AcceptEmailInvitation(ctx, invite.KeyHash, "fixture-password-hash", invite.ExpiresAt); !errors.Is(err, domain.ErrEmailChallengeInvalid) {
		t.Fatalf("invitation at the 24-hour boundary: %v", err)
	}
	if _, err := repo.GetByEmail(ctx, invite.Email); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expired invitation created a login: %v", err)
	}
}

func newEmailVerificationTestDB(t *testing.T) (context.Context, *sqlx.DB) {
	t.Helper()
	ctx, db := newAuthTestDB(t)
	migration, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", "000017_email_verification.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(migration)); err != nil {
		t.Fatalf("apply email verification migration: %v", err)
	}
	return ctx, db
}

func emailTestDigest(input string) string {
	digest := sha256.Sum256([]byte(input))
	return hex.EncodeToString(digest[:])
}

func testEmailRegistration(id, email string, now time.Time) domain.EmailRegistration {
	return domain.EmailRegistration{
		KeyHash: emailTestDigest(id), Email: email, CodeMAC: emailTestDigest(id + "-code"),
		CompanyName: "Test company", OwnerName: "Test owner", Timezone: "UTC", PasswordHash: "fixture-hash",
		NoReplyThreshold: domain.DefaultNoReplyThreshold, ResendAt: now.Add(time.Minute),
		ExpiresAt: now.Add(10 * time.Minute), SessionExpiresAt: now.Add(24 * time.Hour),
	}
}

func assertSingleEmailConsumption(t *testing.T, rejected error, consume func() error) {
	t.Helper()
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Go(func() { results <- consume() })
	}
	wg.Wait()
	close(results)
	var accepted, failed int
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, rejected):
			failed++
		default:
			t.Fatalf("concurrent challenge consumption: %v", err)
		}
	}
	if accepted != 1 || failed != 1 {
		t.Fatalf("challenge accepted %d times and rejected %d times", accepted, failed)
	}
}

func createInvitationTestCompany(t *testing.T, ctx context.Context, repo *postgres.UserStorage, email string) int64 {
	t.Helper()
	company, _, err := repo.Register(ctx, domain.Company{
		Name: "Invitation company", Timezone: "UTC", NoReplyThreshold: domain.DefaultNoReplyThreshold,
	}, domain.Employee{Name: "Owner", IsActive: true}, domain.User{Email: email, PasswordHash: "fixture-hash"})
	if err != nil {
		t.Fatal(err)
	}
	return company.ID
}
