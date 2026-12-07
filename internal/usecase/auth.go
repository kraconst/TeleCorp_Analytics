package usecase

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
	"golang.org/x/crypto/bcrypt"
)

const (
	maxPasswordBytes = 72
	// A bcrypt hash at DefaultCost for comparing against absent credentials.
	dummyPasswordHash = "$2a$10$CTkm4V9MZ2UE8Huw1XuQDuYLyNpia/yoZa6gP9DL4JQjuqz0kQJ/O"
)

type AuthUsecase struct {
	repo      AuthRepository
	companies CompanyRepository
	tokens    *JWT
}

func NewAuthUsecase(repo AuthRepository, companies CompanyRepository, tokens *JWT) *AuthUsecase {
	return &AuthUsecase{repo: repo, companies: companies, tokens: tokens}
}

type RegisterInput struct {
	Company   domain.Company
	OwnerName string
	Email     string
	Password  string
}

type AuthSession struct {
	Token string
	User  domain.User
}

type Registration struct {
	AuthSession
	Company domain.Company
}

func (u *AuthUsecase) Register(ctx context.Context, input RegisterInput) (Registration, error) {
	if u.tokens == nil {
		return Registration{}, domain.ErrUnavailable
	}
	company, err := normalizeCompany(input.Company)
	if err != nil {
		return Registration{}, err
	}
	if utf8.RuneCountInString(company.Name) > 255 || utf8.RuneCountInString(company.Timezone) > 64 {
		return Registration{}, fmt.Errorf("%w: company_name or timezone is too long", domain.ErrValidation)
	}
	if company.Timezone == "" {
		company.Timezone = "Europe/Moscow"
	}
	if company.NoReplyThreshold == 0 {
		company.NoReplyThreshold = domain.DefaultNoReplyThreshold
	}
	ownerName := strings.TrimSpace(input.OwnerName)
	if ownerName == "" || utf8.RuneCountInString(ownerName) > 255 {
		return Registration{}, fmt.Errorf("%w: owner_name must contain 1 to 255 characters", domain.ErrValidation)
	}
	email, err := validateEmail(input.Email)
	if err != nil {
		return Registration{}, err
	}
	hash, err := hashPassword(input.Password)
	if err != nil {
		return Registration{}, err
	}

	employee := domain.Employee{Name: ownerName, Position: "Владелец", IsActive: true}
	owner := domain.User{Email: email, PasswordHash: hash, Role: domain.RoleOwner}
	company, owner, err = u.repo.Register(ctx, company, employee, owner)
	if err != nil {
		return Registration{}, err
	}
	result, err := u.session(owner)
	if err != nil {
		return Registration{}, err
	}
	return Registration{AuthSession: result, Company: company}, nil
}

func (u *AuthUsecase) Login(ctx context.Context, email, password string) (AuthSession, error) {
	if u.tokens == nil {
		return AuthSession{}, domain.ErrUnavailable
	}
	email = normalizeEmail(email)
	if email == "" || utf8.RuneCountInString(email) > 255 || password == "" || len(password) > maxPasswordBytes {
		return AuthSession{}, domain.ErrInvalidCredentials
	}
	user, err := u.repo.GetByEmail(ctx, email)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return AuthSession{}, err
	}
	if errors.Is(err, domain.ErrNotFound) || user == nil {
		_ = bcrypt.CompareHashAndPassword([]byte(dummyPasswordHash), []byte(password))
		return AuthSession{}, domain.ErrInvalidCredentials
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		if !errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			_ = bcrypt.CompareHashAndPassword([]byte(dummyPasswordHash), []byte(password))
		}
		return AuthSession{}, domain.ErrInvalidCredentials
	}
	if err := u.checkManagerAccess(ctx, domain.AuthClaims{
		UserID: user.ID, CompanyID: user.CompanyID, Role: user.Role, EmployeeID: user.EmployeeID,
	}); err != nil {
		return AuthSession{}, err
	}
	return u.session(*user)
}

// Authenticate validates the bearer token and checks current manager access.
func (u *AuthUsecase) Authenticate(ctx context.Context, token string) (domain.AuthClaims, error) {
	claims, err := u.tokens.Verify(token)
	if err != nil {
		return domain.AuthClaims{}, domain.ErrInvalidCredentials
	}
	if err := u.checkManagerAccess(ctx, claims); err != nil {
		return domain.AuthClaims{}, err
	}
	return claims, nil
}

func (u *AuthUsecase) checkManagerAccess(ctx context.Context, claims domain.AuthClaims) error {
	if claims.Role != domain.RoleManager {
		return nil
	}
	if claims.EmployeeID == nil || *claims.EmployeeID <= 0 {
		return domain.ErrInvalidCredentials
	}
	if isNilDependency(u.repo) {
		return errors.New("auth repository is not configured")
	}
	active, err := u.repo.HasActiveManager(ctx, claims.CompanyID, claims.UserID, *claims.EmployeeID)
	if err != nil {
		return fmt.Errorf("check manager access: %w", err)
	}
	if !active {
		return domain.ErrInvalidCredentials
	}
	return nil
}

func (u *AuthUsecase) Me(ctx context.Context, claims domain.AuthClaims) (domain.User, domain.Company, error) {
	user, err := u.repo.GetByCompanyAndID(ctx, claims.CompanyID, claims.UserID)
	if err != nil {
		return domain.User{}, domain.Company{}, err
	}
	company, err := u.companies.GetByID(ctx, claims.CompanyID)
	if err != nil {
		return domain.User{}, domain.Company{}, err
	}
	profile := *user
	profile.PasswordHash = ""
	return profile, *company, nil
}

type InviteManagerInput struct {
	Email      string
	Password   string
	EmployeeID int64
}

func (u *AuthUsecase) InviteManager(ctx context.Context, companyID int64, input InviteManagerInput) (domain.User, error) {
	if companyID <= 0 || input.EmployeeID <= 0 {
		return domain.User{}, fmt.Errorf("%w: invalid company_id or employee_id", domain.ErrValidation)
	}
	email, err := validateEmail(input.Email)
	if err != nil {
		return domain.User{}, err
	}
	hash, err := hashPassword(input.Password)
	if err != nil {
		return domain.User{}, err
	}
	user, err := u.repo.InviteManager(ctx, domain.User{
		CompanyID: companyID, Email: email, PasswordHash: hash,
		Role: domain.RoleManager, EmployeeID: &input.EmployeeID,
	})
	user.PasswordHash = ""
	return user, err
}

func (u *AuthUsecase) session(user domain.User) (AuthSession, error) {
	token, err := u.tokens.issue(user)
	if err != nil {
		return AuthSession{}, err
	}
	user.PasswordHash = ""
	return AuthSession{Token: token, User: user}, nil
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validateEmail(email string) (string, error) {
	email = normalizeEmail(email)
	if utf8.RuneCountInString(email) <= 255 {
		address, err := mail.ParseAddress(email)
		if err == nil && address.Address == email {
			return email, nil
		}
	}
	return "", fmt.Errorf("%w: invalid email", domain.ErrValidation)
}

func hashPassword(password string) (string, error) {
	if utf8.RuneCountInString(password) < 8 || len(password) > maxPasswordBytes || strings.TrimSpace(password) == "" {
		return "", fmt.Errorf("%w: password must contain at least 8 characters and at most 72 bytes", domain.ErrValidation)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return string(hash), nil
}
