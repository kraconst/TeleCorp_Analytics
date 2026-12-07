package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"golang.org/x/crypto/bcrypt"
)

const authTestSecret = "test-only-key-with-more-than-32-bytes"

type authRepoStub struct {
	register func(domain.Company, domain.Employee, domain.User) (domain.Company, domain.User, error)
	login    func(string) (*domain.User, error)
	invite   func(domain.User) (domain.User, error)
}

func (s *authRepoStub) Register(_ context.Context, company domain.Company, employee domain.Employee, user domain.User) (domain.Company, domain.User, error) {
	return s.register(company, employee, user)
}

func (s *authRepoStub) GetByEmail(_ context.Context, email string) (*domain.User, error) {
	return s.login(email)
}

func (s *authRepoStub) GetByCompanyAndID(context.Context, int64, int64) (*domain.User, error) {
	return nil, domain.ErrNotFound
}

func (s *authRepoStub) HasActiveManager(context.Context, int64, int64, int64) (bool, error) {
	return false, nil
}

func (s *authRepoStub) InviteManager(_ context.Context, user domain.User) (domain.User, error) {
	return s.invite(user)
}

func authTestJWT(t *testing.T) *JWT {
	t.Helper()
	jwt, err := NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return jwt
}

func TestAuthRegisterAndLogin(t *testing.T) {
	const password = "пример-пароля"
	const email = "owner@example.test"
	employeeID := int64(19)
	var savedUser domain.User
	repo := &authRepoStub{
		register: func(company domain.Company, employee domain.Employee, user domain.User) (domain.Company, domain.User, error) {
			if company.Name != "Acme" || company.Timezone != "Europe/Moscow" ||
				company.NoReplyThreshold != domain.DefaultNoReplyThreshold {
				t.Fatalf("unexpected company: %+v", company)
			}
			if employee.Name != "Owner" || employee.Position != "Владелец" || !employee.IsActive {
				t.Fatalf("unexpected owner employee: %+v", employee)
			}
			if user.Email != email || user.Role != domain.RoleOwner ||
				bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
				t.Fatal("registration did not provide normalized credentials and a bcrypt hash")
			}
			company.ID, user.CompanyID, user.ID, user.EmployeeID = 42, 42, 71, &employeeID
			savedUser = user
			return company, user, nil
		},
		login: func(value string) (*domain.User, error) {
			if value != email {
				return nil, domain.ErrNotFound
			}
			return &savedUser, nil
		},
	}
	auth := NewAuthUsecase(repo, nil, authTestJWT(t))
	result, err := auth.Register(t.Context(), RegisterInput{
		Company: domain.Company{Name: " Acme "}, OwnerName: " Owner ", Email: " Owner@Example.Test ",
		Password: password,
	})
	if err != nil || result.Company.ID != 42 || result.User.PasswordHash != "" {
		t.Fatalf("unexpected registration result, company ID %d: %v", result.Company.ID, err)
	}
	claims, err := auth.Authenticate(t.Context(), result.Token)
	if err != nil || claims.UserID != 71 || claims.CompanyID != 42 || claims.Role != domain.RoleOwner ||
		claims.EmployeeID == nil || *claims.EmployeeID != employeeID {
		t.Fatalf("unexpected token claims: %+v, err=%v", claims, err)
	}

	session, err := auth.Login(t.Context(), " OWNER@EXAMPLE.TEST ", password)
	if err != nil || session.User.ID != 71 || session.Token == "" || session.User.PasswordHash != "" {
		t.Fatalf("login did not return a safe session: %v", err)
	}
	for _, test := range []struct {
		email    string
		password string
	}{
		{email, "wrong-password"},
		{"missing@example.test", password},
		{email, strings.Repeat("x", 73)},
	} {
		if _, err := auth.Login(t.Context(), test.email, test.password); !errors.Is(err, domain.ErrInvalidCredentials) {
			t.Fatalf("expected identical invalid credentials error, got %v", err)
		}
	}
}

func TestAuthValidationBeforePersistence(t *testing.T) {
	auth := NewAuthUsecase(nil, nil, authTestJWT(t))
	for _, password := range []string{"", "1234567", "        ", strings.Repeat("я", 37)} {
		_, err := auth.Register(t.Context(), RegisterInput{
			Company: domain.Company{Name: "Acme"}, OwnerName: "Owner", Email: "owner@example.test", Password: password,
		})
		if !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("expected registration validation, got %v", err)
		}
	}
	if _, err := auth.InviteManager(t.Context(), 42, InviteManagerInput{EmployeeID: -1}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected invitation validation, got %v", err)
	}
	users := NewUserUsecase(nil, nil)
	if _, err := users.Create(t.Context(), domain.User{
		CompanyID: 42, Email: "user@example.test", PasswordHash: " \t ",
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected whitespace hash validation, got %v", err)
	}
}

func TestAuthInviteManagerScopesAndHashes(t *testing.T) {
	const password = "invite-password"
	repo := &authRepoStub{
		invite: func(user domain.User) (domain.User, error) {
			if user.CompanyID != 42 || user.EmployeeID == nil || *user.EmployeeID != 19 ||
				user.Email != "manager@example.test" || user.Role != domain.RoleManager ||
				bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
				t.Fatal("invitation did not provide scoped and hashed manager credentials")
			}
			user.ID = 88
			return user, nil
		},
	}
	auth := NewAuthUsecase(repo, nil, authTestJWT(t))
	input := InviteManagerInput{Email: " MANAGER@EXAMPLE.TEST ", Password: password, EmployeeID: 19}
	user, err := auth.InviteManager(t.Context(), 42, input)
	if err != nil || user.ID != 88 || user.PasswordHash != "" {
		t.Fatalf("unexpected invited user ID %d: %v", user.ID, err)
	}
	repo.invite = func(domain.User) (domain.User, error) { return domain.User{}, domain.ErrNotFound }
	if _, err := auth.InviteManager(t.Context(), 42, input); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected employee not found, got %v", err)
	}
}

func TestJWTRejectsInvalidSignedClaims(t *testing.T) {
	jwt := authTestJWT(t)
	now := time.Now().Unix()
	valid := jwtPayload{
		Subject: "9007199254740993", CompanyID: 42, Role: domain.RoleOwner, IssuedAt: now - 10, ExpiresAt: now + 60,
	}
	for _, test := range []struct {
		name   string
		change func(*jwtPayload)
		valid  bool
	}{
		{"precise integer subject", func(*jwtPayload) {}, true},
		{"expired", func(p *jwtPayload) { p.ExpiresAt = now }, false},
		{"future issued at", func(p *jwtPayload) { p.IssuedAt = now + 60 }, false},
		{"missing issued at", func(p *jwtPayload) { p.IssuedAt = 0 }, false},
		{"invalid role", func(p *jwtPayload) { p.Role = "admin" }, false},
		{"invalid company", func(p *jwtPayload) { p.CompanyID = 0 }, false},
		{"invalid subject", func(p *jwtPayload) { p.Subject = "-1" }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload := valid
			test.change(&payload)
			data, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			input := jwtHeader + "." + jwtEncoding.EncodeToString(data)
			token := input + "." + jwtEncoding.EncodeToString(jwt.sign(input))
			claims, err := jwt.Verify(token)
			if test.valid {
				if err != nil || claims.UserID != 9007199254740993 {
					t.Fatalf("expected exact subject, got %d, err=%v", claims.UserID, err)
				}
			} else if !errors.Is(err, errInvalidToken) {
				t.Fatalf("expected invalid access token, got %v", err)
			}
		})
	}
}
