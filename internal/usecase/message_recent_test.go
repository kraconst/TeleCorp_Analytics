package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
)

type recentTestMessages struct {
	MessageRepository
	messages  []domain.Message
	err       error
	calls     int
	companyID int64
	chatID    int64
	onRead    func()
}

func (r *recentTestMessages) ListLatestByChat(_ context.Context, companyID, chatID int64, limit int) ([]domain.Message, error) {
	r.calls++
	r.companyID, r.chatID = companyID, chatID
	if r.onRead != nil {
		r.onRead()
	}
	if r.err != nil {
		return nil, r.err
	}
	return r.messages[max(0, len(r.messages)-limit):], nil
}

type recentTestEnv struct {
	messages *recentTestMessages
	accounts *accessTestAccounts
	logs     *accessTestLog
	usecase  *MessageUsecase
	manager  context.Context
}

func newRecentTestEnv() recentTestEnv {
	employeeID := int64(24)
	env := recentTestEnv{
		messages: &recentTestMessages{messages: []domain.Message{{ID: 1}, {ID: 2}, {ID: 3}}},
		accounts: &accessTestAccounts{account: domain.Account{ID: 11, CompanyID: 6, EmployeeID: employeeID}},
		logs:     &accessTestLog{},
		manager: domain.WithAuthClaims(context.Background(), domain.AuthClaims{
			CompanyID: 6, UserID: 52, Role: domain.RoleManager, EmployeeID: &employeeID,
		}),
	}
	env.usecase = NewMessageUsecase(env.messages, &accessTestChats{chat: domain.Chat{ID: 17, AccountID: 11}}, env.accounts)
	env.usecase.SetAccessLogRepository(env.logs)
	return env
}

func TestListRecentByChatReturnsLatestAndAuditsOnce(t *testing.T) {
	env := newRecentTestEnv()
	got, err := env.usecase.ListRecentByChat(env.manager, 6, 17, 2)
	if err != nil || len(got) != 2 || got[0].ID != 2 || got[1].ID != 3 {
		t.Fatalf("expected the latest two messages in order, got %v, %v", got, err)
	}
	if env.messages.companyID != 6 || env.messages.chatID != 17 {
		t.Fatalf("unexpected repository scope: %+v", env.messages)
	}
	if env.logs.calls != 1 || env.logs.companyID != 6 || env.logs.userID != 52 || env.logs.chatID != 17 {
		t.Fatalf("expected one trusted audit record, got %+v", env.logs)
	}

	env.messages.messages = nil
	got, err = env.usecase.ListRecentByChat(context.Background(), 6, 17, 2)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("expected a non-nil empty history in development mode, got %v, %v", got, err)
	}
	if env.logs.calls != 1 {
		t.Fatalf("development read must not be audited, got %d records", env.logs.calls)
	}
}

func TestListRecentByChatValidation(t *testing.T) {
	for name, args := range map[string]struct {
		companyID, chatID int64
		limit             int
	}{
		"company": {0, 17, 10}, "chat": {6, 0, 10}, "zero limit": {6, 17, 0}, "large limit": {6, 17, 101},
	} {
		t.Run(name, func(t *testing.T) {
			env := newRecentTestEnv()
			_, err := env.usecase.ListRecentByChat(env.manager, args.companyID, args.chatID, args.limit)
			if !errors.Is(err, domain.ErrValidation) || env.messages.calls != 0 || env.logs.calls != 0 {
				t.Fatalf("expected validation before any read, got %v", err)
			}
		})
	}
}

func TestListRecentByChatAccess(t *testing.T) {
	t.Run("another manager", func(t *testing.T) {
		env := newRecentTestEnv()
		env.accounts.account.EmployeeID++
		_, err := env.usecase.ListRecentByChat(env.manager, 6, 17, 2)
		if !errors.Is(err, domain.ErrForbidden) || env.messages.calls != 0 || env.logs.calls != 0 {
			t.Fatalf("expected denial before reading, got %v", err)
		}
	})
	t.Run("another company", func(t *testing.T) {
		env := newRecentTestEnv()
		env.accounts.account.CompanyID++
		_, err := env.usecase.ListRecentByChat(env.manager, 6, 17, 2)
		if !errors.Is(err, domain.ErrNotFound) || env.messages.calls != 0 || env.logs.calls != 0 {
			t.Fatalf("expected hidden chat, got %v", err)
		}
	})
	t.Run("revoked while reading", func(t *testing.T) {
		env := newRecentTestEnv()
		env.messages.onRead = func() { env.accounts.account.EmployeeID++ }
		got, err := env.usecase.ListRecentByChat(env.manager, 6, 17, 2)
		if got != nil || !errors.Is(err, domain.ErrForbidden) || env.logs.calls != 0 {
			t.Fatalf("expected denial after reading, got %v, %v", got, err)
		}
	})
}

func TestListRecentByChatFailures(t *testing.T) {
	t.Run("repository error", func(t *testing.T) {
		env := newRecentTestEnv()
		env.messages.err = errors.New("read failed")
		if _, err := env.usecase.ListRecentByChat(env.manager, 6, 17, 2); !errors.Is(err, env.messages.err) || env.logs.calls != 0 {
			t.Fatalf("expected storage error without audit, got %v", err)
		}
	})
	t.Run("audit error is not classified as a missing chat", func(t *testing.T) {
		env := newRecentTestEnv()
		env.logs.err = domain.ErrNotFound
		got, err := env.usecase.ListRecentByChat(env.manager, 6, 17, 2)
		if got != nil || err == nil || errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected internal audit failure, got %v, %v", got, err)
		}
	})
	t.Run("missing audit log", func(t *testing.T) {
		env := newRecentTestEnv()
		env.usecase.SetAccessLogRepository(nil)
		if _, err := env.usecase.ListRecentByChat(env.manager, 6, 17, 2); err == nil || env.messages.calls != 0 {
			t.Fatalf("expected failure before reading, got %v", err)
		}
	})
	t.Run("repository without recent messages", func(t *testing.T) {
		env := newRecentTestEnv()
		env.usecase.messages = &analyticsMessages{messages: []domain.Message{{ID: 1}}}
		got, err := env.usecase.ListRecentByChat(env.manager, 6, 17, 2)
		if got != nil || err == nil || env.logs.calls != 0 {
			t.Fatalf("expected an explicit error, got %v, %v", got, err)
		}
	})
}
