package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
)

type accessTestChats struct {
	ChatRepository
	chat   domain.Chat
	filter domain.ChatFilter
}

func (r *accessTestChats) GetByID(_ context.Context, id int64) (*domain.Chat, error) {
	chat := r.chat
	chat.ID = id
	return &chat, nil
}

func (r *accessTestChats) ListByFilter(_ context.Context, filter domain.ChatFilter) ([]domain.Chat, error) {
	r.filter = filter
	return []domain.Chat{r.chat}, nil
}

type accessTestAccounts struct {
	AccountRepository
	account       domain.Account
	listCompanyID int64
	listEmployee  int64
}

func (r *accessTestAccounts) GetByID(_ context.Context, id int64) (*domain.Account, error) {
	if id != r.account.ID {
		return nil, domain.ErrNotFound
	}
	return &r.account, nil
}

func (r *accessTestAccounts) ListByEmployee(_ context.Context, companyID, employeeID int64) ([]domain.Account, error) {
	r.listCompanyID = companyID
	r.listEmployee = employeeID
	return []domain.Account{r.account}, nil
}

type accessTestLog struct {
	calls     int
	companyID int64
	userID    int64
	chatID    int64
	err       error
}

func (r *accessTestLog) RecordMessageRead(_ context.Context, companyID, userID, chatID int64) error {
	r.calls++
	r.companyID, r.userID, r.chatID = companyID, userID, chatID
	return r.err
}

func TestManagerChatAndAccountScope(t *testing.T) {
	employeeID := int64(24)
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{
		CompanyID: 6, UserID: 52, Role: domain.RoleManager, EmployeeID: &employeeID,
	})
	chats := &accessTestChats{chat: domain.Chat{ID: 17, AccountID: 11}}
	accounts := &accessTestAccounts{account: domain.Account{ID: 11, CompanyID: 6, EmployeeID: employeeID}}
	chatUsecase := NewChatUsecase(chats, nil, nil, accounts)
	accountUsecase := NewAccountUsecase(accounts, nil)

	ignoredEmployeeID := int64(-1)
	_, err := chatUsecase.ListByFilter(ctx, domain.ChatFilter{CompanyID: 6, EmployeeID: &ignoredEmployeeID})
	if err != nil || chats.filter.EmployeeID == nil || *chats.filter.EmployeeID != employeeID {
		t.Fatalf("expected trusted chat employee scope, got %+v, %v", chats.filter, err)
	}
	_, err = accountUsecase.List(ctx, 6)
	if err != nil || accounts.listCompanyID != 6 || accounts.listEmployee != employeeID {
		t.Fatalf("expected trusted account scope, got company=%d employee=%d, %v", accounts.listCompanyID, accounts.listEmployee, err)
	}

	if _, err := chatUsecase.GetByID(ctx, 6, 17); err != nil {
		t.Fatal(err)
	}
	accounts.account.EmployeeID++
	if _, err := chatUsecase.GetByID(ctx, 6, 17); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected same-tenant denial, got %v", err)
	}
	if _, err := accountUsecase.GetByID(ctx, 6, 11); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected same-tenant account denial, got %v", err)
	}
	accounts.account.CompanyID++
	if _, err := chatUsecase.GetByID(ctx, 6, 17); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected cross-tenant chat hidden, got %v", err)
	}
	if _, err := accountUsecase.GetByID(ctx, 6, 11); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected cross-tenant account hidden, got %v", err)
	}
}

func TestMessageHistoryAudit(t *testing.T) {
	employeeID := int64(24)
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{
		CompanyID: 6, UserID: 52, Role: domain.RoleManager, EmployeeID: &employeeID,
	})
	chats := &accessTestChats{chat: domain.Chat{ID: 17, AccountID: 11}}
	accounts := &accessTestAccounts{account: domain.Account{ID: 11, CompanyID: 6, EmployeeID: employeeID}}
	history := &analyticsMessages{}
	logs := &accessTestLog{}
	u := NewMessageUsecase(history, chats, accounts)
	u.SetAccessLogRepository(logs)

	got, err := u.ListByChat(ctx, 6, 17, 20, 0)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty history: got %v, %v", got, err)
	}
	if logs.calls != 1 || logs.companyID != 6 || logs.userID != 52 || logs.chatID != 17 {
		t.Fatalf("missing trusted audit scope: %+v", logs)
	}
	if _, err := u.Analytics(ctx, 6, 17); err != nil {
		t.Fatalf("analytics: %v", err)
	}
	if _, err := u.ListByChat(context.Background(), 6, 17, 20, 0); err != nil {
		t.Fatalf("development history: %v", err)
	}

	history.err = errors.New("read failed")
	if _, err := u.ListByChat(ctx, 6, 17, 20, 0); !errors.Is(err, history.err) {
		t.Fatalf("expected history storage error, got %v", err)
	}
	history.err = nil
	accounts.account.EmployeeID++
	if _, err := u.ListByChat(ctx, 6, 17, 20, 0); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected denied history, got %v", err)
	}
	if logs.calls != 1 {
		t.Fatalf("expected only authenticated history success to audit, got %d", logs.calls)
	}
	accounts.account.EmployeeID = employeeID
	logs.err = domain.ErrNotFound
	history.messages = []domain.Message{{ID: 1}}
	got, err = u.ListByChat(ctx, 6, 17, 20, 0)
	if got != nil || err == nil || errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected internal audit failure with no history, got %v, %v", got, err)
	}

	var missingLog *accessTestLog
	u.SetAccessLogRepository(missingLog)
	reads := history.calls
	if got, err = u.ListByChat(ctx, 6, 17, 20, 0); got != nil || err == nil || history.calls != reads {
		t.Fatalf("missing log must fail before reading messages, got %v, %v", got, err)
	}
}

func TestChatReadFailsClosedWithMissingAccountRepository(t *testing.T) {
	chats := &accessTestChats{chat: domain.Chat{ID: 17, AccountID: 11}}
	history := &analyticsMessages{}
	var accounts *accessTestAccounts
	chatUsecase := NewChatUsecase(chats, nil, nil, accounts)
	messageUsecase := NewMessageUsecase(history, chats, accounts)
	ctx := context.Background()
	if _, err := chatUsecase.GetByID(ctx, 6, 17); err == nil {
		t.Fatal("expected chat read to fail")
	}
	if _, err := messageUsecase.ListByChat(ctx, 6, 17, 20, 0); err == nil {
		t.Fatal("expected message history to fail")
	}
	if _, err := messageUsecase.Analytics(ctx, 6, 17); err == nil || history.calls != 0 {
		t.Fatalf("analytics must fail before reading messages, got %v", err)
	}
}
