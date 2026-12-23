package usecase

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

const (
	emailCodeLifetime         = 10 * time.Minute
	emailResendDelay          = time.Minute
	emailRegistrationLifetime = 24 * time.Hour
	emailInvitationLifetime   = 24 * time.Hour
	emailDeliveryTimeout      = 10 * time.Second
	emailTokenBytes           = 32
	emailCodeDigits           = 6
	emailCodeReissueAttempts  = 3
)

// EmailChallengeRepository serializes challenge changes and creates the user
// in the same transaction in which the proof is consumed.
type EmailChallengeRepository interface {
	CreateEmailRegistration(ctx context.Context, registration domain.EmailRegistration, now time.Time) error
	ReissueEmailRegistration(ctx context.Context, keyHash, email, codeMAC string, now, expiresAt, resendAt time.Time) (domain.EmailRegistration, error)
	ConfirmEmailRegistration(ctx context.Context, keyHash, codeMAC string, now time.Time) (domain.Company, domain.User, error)
	CreateEmailInvitation(ctx context.Context, invitation domain.EmailInvitation) error
	AcceptEmailInvitation(ctx context.Context, keyHash, passwordHash string, now time.Time) (domain.User, error)
}

type EmailVerificationSender interface {
	SendRegistrationCode(ctx context.Context, email, code string) error
	SendEmployeeInvitation(ctx context.Context, email, token string) error
}

type EmailVerification struct {
	VerificationToken string    `json:"verification_token"`
	MaskedEmail       string    `json:"masked_email"`
	ExpiresAt         time.Time `json:"expires_at"`
	ResendAt          time.Time `json:"resend_at"`
	DeliveryFailed    bool      `json:"delivery_failed,omitempty"`
}

type EmailVerificationUsecase struct {
	auth   *AuthUsecase
	repo   EmailChallengeRepository
	sender EmailVerificationSender
	now    func() time.Time
}

func NewEmailVerificationUsecase(auth *AuthUsecase, repo EmailChallengeRepository, sender EmailVerificationSender) *EmailVerificationUsecase {
	return &EmailVerificationUsecase{auth: auth, repo: repo, sender: sender, now: time.Now}
}

func (u *EmailVerificationUsecase) StartRegistration(ctx context.Context, input RegisterInput) (EmailVerification, error) {
	if !u.available() || isNilDependency(u.sender) {
		return EmailVerification{}, domain.ErrUnavailable
	}
	registration, err := registrationDraft(input)
	if err != nil {
		return EmailVerification{}, err
	}
	code, err := newEmailCode()
	if err != nil {
		return EmailVerification{}, err
	}
	token, key := newEmailToken()
	now := u.now().UTC()
	registration.KeyHash = emailTokenHash(key)
	registration.CodeMAC = emailCodeMAC(key, code)
	registration.ExpiresAt = now.Add(emailCodeLifetime)
	registration.ResendAt = now.Add(emailResendDelay)
	registration.SessionExpiresAt = now.Add(emailRegistrationLifetime)
	if err := u.repo.CreateEmailRegistration(ctx, registration, now); err != nil {
		return EmailVerification{}, err
	}
	return u.deliverRegistration(ctx, registration, token, code), nil
}

func (u *EmailVerificationUsecase) ResendRegistration(ctx context.Context, rawToken, email string) (EmailVerification, error) {
	if !u.available() || isNilDependency(u.sender) {
		return EmailVerification{}, domain.ErrUnavailable
	}
	key, err := decodeEmailToken(rawToken)
	if err != nil {
		return EmailVerification{}, err
	}
	email = strings.TrimSpace(email)
	if email != "" {
		email, err = validateEmail(email)
		if err != nil {
			return EmailVerification{}, err
		}
	}
	now := u.now().UTC()
	keyHash := emailTokenHash(key)
	for range emailCodeReissueAttempts {
		code, err := newEmailCode()
		if err != nil {
			return EmailVerification{}, err
		}
		registration, err := u.repo.ReissueEmailRegistration(ctx, keyHash, email, emailCodeMAC(key, code),
			now, now.Add(emailCodeLifetime), now.Add(emailResendDelay))
		if errors.Is(err, domain.ErrConflict) {
			continue
		}
		if err != nil {
			return EmailVerification{}, err
		}
		return u.deliverRegistration(ctx, registration, rawToken, code), nil
	}
	return EmailVerification{}, domain.ErrConflict
}

func (u *EmailVerificationUsecase) ConfirmRegistration(ctx context.Context, rawToken, code string) (Registration, error) {
	if !u.available() {
		return Registration{}, domain.ErrUnavailable
	}
	key, err := decodeEmailToken(rawToken)
	if err != nil {
		return Registration{}, err
	}
	if !isEmailCode(code) {
		return Registration{}, domain.ErrEmailChallengeInvalid
	}
	company, owner, err := u.repo.ConfirmEmailRegistration(ctx, emailTokenHash(key), emailCodeMAC(key, code), u.now().UTC())
	if err != nil {
		return Registration{}, err
	}
	session, err := u.auth.session(owner)
	if err != nil {
		return Registration{}, err
	}
	return Registration{AuthSession: session, Company: company}, nil
}

func (u *EmailVerificationUsecase) IssueInvitation(ctx context.Context, companyID, employeeID int64, email string) error {
	if companyID <= 0 || employeeID <= 0 {
		return fmt.Errorf("%w: invalid company_id or employee_id", domain.ErrValidation)
	}
	if _, ok := domain.AuthClaimsFrom(ctx); !ok {
		return domain.ErrForbidden
	}
	if err := requireOwner(ctx, companyID); err != nil {
		return err
	}
	if !u.available() || isNilDependency(u.sender) {
		return domain.ErrUnavailable
	}
	email, err := validateEmail(email)
	if err != nil {
		return err
	}
	token, key := newEmailToken()
	now := u.now().UTC()
	invitation := domain.EmailInvitation{
		KeyHash: emailTokenHash(key), CompanyID: companyID, EmployeeID: employeeID, Email: email,
		SentAt: now, ExpiresAt: now.Add(emailInvitationLifetime),
	}
	if err := u.repo.CreateEmailInvitation(ctx, invitation); err != nil {
		return err
	}
	sendCtx, cancel := context.WithTimeout(ctx, emailDeliveryTimeout)
	defer cancel()
	if err := u.sender.SendEmployeeInvitation(sendCtx, email, token); err != nil {
		return fmt.Errorf("%w: invitation email delivery failed", domain.ErrUnavailable)
	}
	return nil
}

func (u *EmailVerificationUsecase) AcceptInvitation(ctx context.Context, rawToken, password string) (AuthSession, error) {
	if !u.available() {
		return AuthSession{}, domain.ErrUnavailable
	}
	key, err := decodeEmailToken(rawToken)
	if err != nil {
		return AuthSession{}, err
	}
	passwordHash, err := hashPassword(password)
	if err != nil {
		return AuthSession{}, err
	}
	user, err := u.repo.AcceptEmailInvitation(ctx, emailTokenHash(key), passwordHash, u.now().UTC())
	if err != nil {
		return AuthSession{}, err
	}
	return u.auth.session(user)
}

func (u *EmailVerificationUsecase) available() bool {
	return u != nil && u.auth != nil && u.auth.tokens != nil && !isNilDependency(u.repo)
}

func (u *EmailVerificationUsecase) deliverRegistration(ctx context.Context, registration domain.EmailRegistration, token, code string) EmailVerification {
	sendCtx, cancel := context.WithTimeout(ctx, emailDeliveryTimeout)
	defer cancel()
	err := u.sender.SendRegistrationCode(sendCtx, registration.Email, code)
	return EmailVerification{
		VerificationToken: token, MaskedEmail: maskRegistrationEmail(registration.Email),
		ExpiresAt: registration.ExpiresAt, ResendAt: registration.ResendAt, DeliveryFailed: err != nil,
	}
}

func registrationDraft(input RegisterInput) (domain.EmailRegistration, error) {
	company, err := normalizeCompany(input.Company)
	if err != nil {
		return domain.EmailRegistration{}, err
	}
	if utf8.RuneCountInString(company.Name) > 255 || utf8.RuneCountInString(company.Timezone) > 64 {
		return domain.EmailRegistration{}, fmt.Errorf("%w: company_name or timezone is too long", domain.ErrValidation)
	}
	if company.Timezone == "" {
		company.Timezone = "Europe/Moscow"
	}
	if company.NoReplyThreshold == 0 {
		company.NoReplyThreshold = domain.DefaultNoReplyThreshold
	}
	ownerName := strings.TrimSpace(input.OwnerName)
	if ownerName == "" || utf8.RuneCountInString(ownerName) > 255 {
		return domain.EmailRegistration{}, fmt.Errorf("%w: owner_name must contain 1 to 255 characters", domain.ErrValidation)
	}
	email, err := validateEmail(input.Email)
	if err != nil {
		return domain.EmailRegistration{}, err
	}
	passwordHash, err := hashPassword(input.Password)
	if err != nil {
		return domain.EmailRegistration{}, err
	}
	return domain.EmailRegistration{
		CompanyName: company.Name, Timezone: company.Timezone, NoReplyThreshold: company.NoReplyThreshold,
		OwnerName: ownerName, Email: email, PasswordHash: passwordHash,
	}, nil
}

func newEmailToken() (string, []byte) {
	key := make([]byte, emailTokenBytes)
	rand.Read(key)
	return base64.RawURLEncoding.EncodeToString(key), key
}

func decodeEmailToken(raw string) ([]byte, error) {
	encoding := base64.RawURLEncoding.Strict()
	if len(raw) != encoding.EncodedLen(emailTokenBytes) {
		return nil, domain.ErrEmailChallengeInvalid
	}
	key, err := encoding.DecodeString(raw)
	if err != nil || len(key) != emailTokenBytes {
		return nil, domain.ErrEmailChallengeInvalid
	}
	return key, nil
}

func emailTokenHash(key []byte) string {
	hash := sha256.Sum256(key)
	return hex.EncodeToString(hash[:])
}

func newEmailCode() (string, error) {
	code, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("generate email verification code: %w", err)
	}
	return fmt.Sprintf("%06d", code.Int64()), nil
}

func isEmailCode(code string) bool {
	if len(code) != emailCodeDigits {
		return false
	}
	for _, digit := range code {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

func emailCodeMAC(key []byte, code string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(code))
	return hex.EncodeToString(mac.Sum(nil))
}

func maskRegistrationEmail(email string) string {
	at := strings.LastIndexByte(email, '@')
	if at <= 0 {
		return "***"
	}
	_, firstSize := utf8.DecodeRuneInString(email[:at])
	if firstSize == at {
		return "***" + email[at:]
	}
	return email[:firstSize] + "***" + email[at:]
}
