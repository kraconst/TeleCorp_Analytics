package usecase

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"golang.org/x/crypto/bcrypt"
)

const emailProofTestPassword = "test-password-3416"

type emailProofRepoStub struct {
	createRegistration  func(domain.EmailRegistration, time.Time) error
	reissueRegistration func(string, string, string, time.Time, time.Time, time.Time) (domain.EmailRegistration, error)
	confirmRegistration func(string, string, time.Time) (domain.Company, domain.User, error)
	createInvitation    func(domain.EmailInvitation) error
	acceptInvitation    func(string, string, time.Time) (domain.User, error)
}

func (s emailProofRepoStub) CreateEmailRegistration(_ context.Context, r domain.EmailRegistration, now time.Time) error {
	return s.createRegistration(r, now)
}

func (s emailProofRepoStub) ReissueEmailRegistration(_ context.Context, keyHash, email, mac string, now, expiresAt, resendAt time.Time) (domain.EmailRegistration, error) {
	return s.reissueRegistration(keyHash, email, mac, now, expiresAt, resendAt)
}

func (s emailProofRepoStub) ConfirmEmailRegistration(_ context.Context, keyHash, mac string, now time.Time) (domain.Company, domain.User, error) {
	return s.confirmRegistration(keyHash, mac, now)
}

func (s emailProofRepoStub) CreateEmailInvitation(_ context.Context, invite domain.EmailInvitation) error {
	return s.createInvitation(invite)
}

func (s emailProofRepoStub) AcceptEmailInvitation(_ context.Context, keyHash, passwordHash string, now time.Time) (domain.User, error) {
	return s.acceptInvitation(keyHash, passwordHash, now)
}

type emailProofSenderStub struct {
	registration func(context.Context, string, string) error
	invitation   func(context.Context, string, string) error
}

func (s emailProofSenderStub) SendRegistrationCode(ctx context.Context, email, code string) error {
	return s.registration(ctx, email, code)
}

func (s emailProofSenderStub) SendEmployeeInvitation(ctx context.Context, email, token string) error {
	return s.invitation(ctx, email, token)
}

func TestEmailProofRegistrationCreatesSessionAfterRepositoryConfirmation(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 20, 30, 0, time.UTC)
	var saved domain.EmailRegistration
	var sentCode string
	var confirmed bool
	employeeID := int64(23)
	repo := emailProofRepoStub{
		createRegistration: func(r domain.EmailRegistration, createTime time.Time) error {
			if !createTime.Equal(now) {
				t.Fatal("unexpected registration time")
			}
			saved = r
			return nil
		},
		confirmRegistration: func(keyHash, mac string, confirmTime time.Time) (domain.Company, domain.User, error) {
			if keyHash != saved.KeyHash || mac != saved.CodeMAC || !confirmTime.Equal(now) || confirmed {
				return domain.Company{}, domain.User{}, domain.ErrEmailChallengeInvalid
			}
			confirmed = true
			return domain.Company{ID: 41, Name: saved.CompanyName}, domain.User{
				ID: 53, CompanyID: 41, EmployeeID: &employeeID, Email: saved.Email, Role: domain.RoleOwner, PasswordHash: saved.PasswordHash,
			}, nil
		},
	}
	sender := emailProofSenderStub{registration: func(ctx context.Context, email, code string) error {
		deadline, hasDeadline := ctx.Deadline()
		if !hasDeadline || time.Until(deadline) > emailDeliveryTimeout || email != "owner@example.test" || !isEmailCode(code) {
			t.Fatal("invalid delivery inputs or missing email timeout")
		}
		sentCode = code
		return nil
	}}
	jwt := authTestJWT(t)
	u := NewEmailVerificationUsecase(NewAuthUsecase(nil, nil, jwt), repo, sender)
	u.now = func() time.Time { return now }
	verification, err := u.StartRegistration(t.Context(), RegisterInput{
		Company: domain.Company{Name: " Acme "}, OwnerName: " Owner ", Email: "OWNER@example.test", Password: emailProofTestPassword,
	})
	if err != nil || confirmed || verification.DeliveryFailed || verification.MaskedEmail != "o***@example.test" || sentCode == "" {
		t.Fatalf("unexpected pending registration: %v", err)
	}
	if saved.CompanyName != "Acme" || saved.Timezone != "Europe/Moscow" || saved.OwnerName != "Owner" ||
		saved.NoReplyThreshold != domain.DefaultNoReplyThreshold || !saved.SessionExpiresAt.Equal(now.Add(emailRegistrationLifetime)) ||
		!verification.ExpiresAt.Equal(now.Add(emailCodeLifetime)) || !verification.ResendAt.Equal(now.Add(emailResendDelay)) {
		t.Fatal("registration normalization or deadlines are incorrect")
	}
	key, err := decodeEmailToken(verification.VerificationToken)
	if err != nil || saved.KeyHash != emailTokenHash(key) || saved.CodeMAC != emailCodeMAC(key, sentCode) ||
		bcrypt.CompareHashAndPassword([]byte(saved.PasswordHash), []byte(emailProofTestPassword)) != nil {
		t.Fatal("registration credentials were not converted to expected digests")
	}
	if _, err := u.ConfirmRegistration(t.Context(), verification.VerificationToken, "bad-code"); !errors.Is(err, domain.ErrEmailChallengeInvalid) {
		t.Fatalf("invalid format was accepted: %v", err)
	}
	result, err := u.ConfirmRegistration(t.Context(), verification.VerificationToken, sentCode)
	if err != nil || result.Company.ID != 41 || result.User.PasswordHash != "" || result.Token == "" {
		t.Fatalf("expected an ordinary session after confirmation: %v", err)
	}
	claims, err := jwt.Verify(result.Token)
	if err != nil || claims.Role != domain.RoleOwner || claims.CompanyID != 41 {
		t.Fatalf("unexpected token claims after email verification: %v", err)
	}
	if _, err := u.ConfirmRegistration(t.Context(), verification.VerificationToken, sentCode); !errors.Is(err, domain.ErrEmailChallengeInvalid) {
		t.Fatalf("repository reuse rejection was lost: %v", err)
	}
}

func TestEmailProofResendChangesAddressAndReportsDeliveryFailure(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 20, 30, 0, time.UTC)
	token, key := newEmailToken()
	var persistedMAC string
	var calls int
	var collision = true
	var blocked bool
	repo := emailProofRepoStub{reissueRegistration: func(keyHash, email, mac string, current, expires, resend time.Time) (domain.EmailRegistration, error) {
		if keyHash != emailTokenHash(key) || email != "corrected@example.test" || !current.Equal(now) {
			t.Fatal("reissue did not use the existing proof and normalized address")
		}
		if blocked {
			return domain.EmailRegistration{}, domain.ErrEmailRateLimited
		}
		if collision {
			collision = false
			return domain.EmailRegistration{}, domain.ErrConflict
		}
		persistedMAC = mac
		return domain.EmailRegistration{Email: email, ExpiresAt: expires, ResendAt: resend}, nil
	}}
	sender := emailProofSenderStub{registration: func(_ context.Context, email, code string) error {
		calls++
		if email != "corrected@example.test" || emailCodeMAC(key, code) != persistedMAC {
			t.Fatal("delivery must use the committed replacement address and its code")
		}
		return errors.New("synthetic mail provider failure")
	}}
	u := NewEmailVerificationUsecase(NewAuthUsecase(nil, nil, authTestJWT(t)), repo, sender)
	u.now = func() time.Time { return now }
	if _, err := u.ResendRegistration(t.Context(), token, "invalid-address"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("invalid address was accepted: %v", err)
	}
	verification, err := u.ResendRegistration(t.Context(), token, " Corrected@Example.Test ")
	if err != nil || !verification.DeliveryFailed || verification.VerificationToken != token ||
		verification.MaskedEmail != "c***@example.test" || !verification.ResendAt.Equal(now.Add(emailResendDelay)) {
		t.Fatalf("expected resumable registration after failed delivery: %v", err)
	}
	blocked = true
	if _, err := u.ResendRegistration(t.Context(), token, "corrected@example.test"); !errors.Is(err, domain.ErrEmailRateLimited) || calls != 1 {
		t.Fatalf("blocked reissue called the sender or lost the domain error: %v", err)
	}
}

func TestEmailProofInvitationRequiresOwnerAndEmployeeChosenPassword(t *testing.T) {
	companyID, employeeID := int64(41), int64(23)
	now := time.Date(2026, 12, 14, 10, 20, 30, 0, time.UTC)
	var saved domain.EmailInvitation
	var deliveredToken string
	var accepted bool
	var employeeMissing bool
	var deliveryError error
	repo := emailProofRepoStub{
		createInvitation: func(invite domain.EmailInvitation) error {
			if employeeMissing {
				return domain.ErrNotFound
			}
			saved = invite
			return nil
		},
		acceptInvitation: func(keyHash, passwordHash string, acceptTime time.Time) (domain.User, error) {
			if keyHash != saved.KeyHash || accepted {
				return domain.User{}, domain.ErrEmailChallengeInvalid
			}
			if !acceptTime.Equal(now) || bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(emailProofTestPassword)) != nil {
				t.Fatal("must store a hash of the receiver's password and use the current time")
			}
			accepted = true
			return domain.User{ID: 77, CompanyID: saved.CompanyID, Role: domain.RoleManager, EmployeeID: &saved.EmployeeID, PasswordHash: passwordHash}, nil
		},
	}
	sender := emailProofSenderStub{invitation: func(_ context.Context, email, token string) error {
		if email != "manager@example.test" {
			t.Fatal("invite delivered to the wrong address")
		}
		deliveredToken = token
		return deliveryError
	}}
	jwt := authTestJWT(t)
	u := NewEmailVerificationUsecase(NewAuthUsecase(nil, nil, jwt), repo, sender)
	u.now = func() time.Time { return now }
	ownerCtx := domain.WithAuthClaims(t.Context(), domain.AuthClaims{UserID: 39, CompanyID: companyID, Role: domain.RoleOwner})
	managerCtx := domain.WithAuthClaims(t.Context(), domain.AuthClaims{UserID: 77, CompanyID: companyID, Role: domain.RoleManager, EmployeeID: &employeeID})
	for _, test := range []struct {
		ctx     context.Context
		company int64
	}{{t.Context(), companyID}, {managerCtx, companyID}, {ownerCtx, 42}} {
		if err := u.IssueInvitation(test.ctx, test.company, employeeID, "manager@example.test"); !errors.Is(err, domain.ErrForbidden) || saved.KeyHash != "" {
			t.Fatalf("unexpected authorization outcome: %v", err)
		}
	}
	employeeMissing = true
	if err := u.IssueInvitation(ownerCtx, companyID, employeeID, "manager@example.test"); !errors.Is(err, domain.ErrNotFound) || deliveredToken != "" {
		t.Fatalf("unexpected missing employee outcome: %v", err)
	}
	employeeMissing = false
	if err := u.IssueInvitation(ownerCtx, companyID, employeeID, " MANAGER@Example.Test "); err != nil {
		t.Fatal(err)
	}
	key, err := decodeEmailToken(deliveredToken)
	if err != nil || saved.KeyHash != emailTokenHash(key) || saved.CompanyID != companyID || saved.EmployeeID != employeeID ||
		!saved.SentAt.Equal(now) || !saved.ExpiresAt.Equal(now.Add(emailInvitationLifetime)) {
		t.Fatal("invitation should be scoped to the existing employee and store only a key digest")
	}
	result, err := u.AcceptInvitation(t.Context(), deliveredToken, emailProofTestPassword)
	if err != nil || result.User.PasswordHash != "" {
		t.Fatalf("expected safe session on acceptance: %v", err)
	}
	claims, err := jwt.Verify(result.Token)
	if err != nil || claims.Role != domain.RoleManager || claims.CompanyID != companyID || claims.EmployeeID == nil || *claims.EmployeeID != employeeID {
		t.Fatalf("unexpected manager token: %v", err)
	}
	if _, err := u.AcceptInvitation(t.Context(), deliveredToken, emailProofTestPassword); !errors.Is(err, domain.ErrEmailChallengeInvalid) {
		t.Fatalf("replayed invitation did not retain the rejection: %v", err)
	}
	deliveryError = errors.New("provider returned full recipient manager@example.test")
	err = u.IssueInvitation(ownerCtx, companyID, employeeID, "manager@example.test")
	if !errors.Is(err, domain.ErrUnavailable) || strings.Contains(err.Error(), "manager@example.test") {
		t.Fatal("invitation failure must report an unavailable service and omit provider details")
	}
}
