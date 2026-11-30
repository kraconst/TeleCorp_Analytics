package handler_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/usecase"
)

type rbacAccountRepo struct {
	usecase.AccountRepository
	accounts []domain.Account
}

func (r rbacAccountRepo) GetByID(_ context.Context, id int64) (*domain.Account, error) {
	for _, account := range r.accounts {
		if account.ID == id {
			return &account, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (r rbacAccountRepo) ListByCompany(_ context.Context, companyID int64) ([]domain.Account, error) {
	var accounts []domain.Account
	for _, account := range r.accounts {
		if account.CompanyID == companyID {
			accounts = append(accounts, account)
		}
	}
	return accounts, nil
}

func (r rbacAccountRepo) ListByEmployee(_ context.Context, companyID, employeeID int64) ([]domain.Account, error) {
	var accounts []domain.Account
	for _, account := range r.accounts {
		if account.CompanyID == companyID && account.EmployeeID == employeeID {
			accounts = append(accounts, account)
		}
	}
	return accounts, nil
}

type rbacAuditLog struct {
	reads [][3]int64
	err   error
}

func (s *rbacAuditLog) RecordMessageRead(_ context.Context, companyID, userID, chatID int64) error {
	if s.err != nil {
		return s.err
	}
	s.reads = append(s.reads, [3]int64{companyID, userID, chatID})
	return nil
}

type rbacEmployeeRepo struct {
	usecase.EmployeeRepository
	created domain.Employee
}

func (r *rbacEmployeeRepo) Create(_ context.Context, emp domain.Employee) (int64, error) {
	emp.ID = 1
	r.created = emp
	return emp.ID, nil
}

func (r *rbacEmployeeRepo) GetByID(_ context.Context, id int64) (*domain.Employee, error) {
	if id != r.created.ID {
		return nil, domain.ErrNotFound
	}
	result := r.created
	return &result, nil
}

func TestRBACRolesTenantAndAuditHTTP(t *testing.T) {
	authRepo := authTestUsers(t)
	employeeID := *authRepo.manager.EmployeeID
	accounts := rbacAccountRepo{accounts: []domain.Account{
		{ID: 1, CompanyID: authCompanyID, EmployeeID: employeeID},
		{ID: 2, CompanyID: authCompanyID, EmployeeID: 99},
		{ID: 3, CompanyID: 90, EmployeeID: employeeID},
	}}
	chatRepo := &handlerMockChatRepo{
		getByIDFn: func(ctx context.Context, id int64) (*domain.Chat, error) {
			account, err := accounts.GetByID(ctx, id)
			if err != nil {
				return nil, err
			}
			return &domain.Chat{ID: id, AccountID: account.ID}, nil
		},
		listByFilterFn: func(_ context.Context, f domain.ChatFilter) ([]domain.Chat, error) {
			if f.CompanyID != authCompanyID || f.EmployeeID == nil || *f.EmployeeID != employeeID {
				t.Fatalf("wrong manager chat scope: %+v", f)
			}
			return []domain.Chat{{ID: 1, AccountID: 1}}, nil
		},
	}
	messageRepo := &analyticsMessageRepo{}
	messages := usecase.NewMessageUsecase(messageRepo, chatRepo, accounts)
	audit := &rbacAuditLog{}
	messages.SetAccessLogRepository(audit)
	employees := &rbacEmployeeRepo{}
	h := handler.New(
		usecase.NewAccountUsecase(accounts, employees), usecase.NewEmployeeUsecase(employees),
		messages, nil, usecase.NewChatUsecase(chatRepo, nil, nil, accounts), nil, nil, nil,
		usecase.NewChatSummaryUsecase(&handlerMockSummaryRepo{}, chatRepo, accounts), nil,
	)
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h.SetAuth(usecase.NewAuthUsecase(authRepo, httpAuthCompanyRepo{auth: authRepo}, jwt), false, nil)
	router := setupTestRouter(h)
	owner := "Bearer " + authTestLogin(t, router, authRepo.owner.Email)
	manager := "Bearer " + authTestLogin(t, router, authRepo.manager.Email)

	do := func(method, path, body, bearer string, want int) {
		t.Helper()
		res := authHTTPRequest(router, method, path, body, "", bearer)
		if res.Code != want {
			t.Fatalf("%s %s returned %d, want %d", method, path, res.Code, want)
		}
	}
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/analytics/dashboard"}, {http.MethodGet, "/analytics/accounts"},
		{http.MethodGet, "/employees"}, {http.MethodGet, "/employees/1"},
		{http.MethodPost, "/employees"}, {http.MethodPut, "/employees/1"},
		{http.MethodPatch, "/employees/1"}, {http.MethodPost, "/employees/1/deactivate"},
		{http.MethodGet, "/users"}, {http.MethodGet, "/users/1"},
		{http.MethodPost, "/users"}, {http.MethodPost, "/users/invite"},
		{http.MethodPost, "/accounts"}, {http.MethodPost, "/accounts/1/assign"},
		{http.MethodPost, "/accounts/1/sync"}, {http.MethodPost, "/companies"},
	} {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			assertAuthStatus(t, authHTTPRequest(router, route.method, route.path, "", "", manager), http.StatusForbidden)
		})
	}

	for _, access := range []struct {
		bearer string
		count  int
	}{{owner, 2}, {manager, 1}} {
		response := authHTTPRequest(router, http.MethodGet, "/accounts?company_id=90", "", "", access.bearer)
		assertAuthStatus(t, response, http.StatusOK)
		items := decodeAuthResponse[[]domain.Account](t, response)
		if len(items) != access.count || items[0].ID != 1 {
			t.Fatalf("unexpected scoped accounts: %v", items)
		}
	}
	do(http.MethodGet, "/accounts/2?company_id=90", "", owner, http.StatusOK)
	do(http.MethodGet, "/accounts/2", "", manager, http.StatusForbidden)
	do(http.MethodGet, "/accounts/3?company_id=90", "", owner, http.StatusNotFound)
	do(http.MethodGet, "/companies/90?company_id=90", "", owner, http.StatusNotFound)
	do(http.MethodGet, "/chats?company_id=90&employee_id=ignored", "", manager, http.StatusOK)
	do(http.MethodGet, "/chats/2", "", manager, http.StatusForbidden)
	do(http.MethodPost, "/chats/2/status", `{"status":"lost"}`, manager, http.StatusForbidden)
	do(http.MethodGet, "/chats/2/analytics", "", manager, http.StatusForbidden)
	do(http.MethodGet, "/chats/2/summary", "", manager, http.StatusForbidden)
	do(http.MethodPost, "/chats/2/summary", "{}", manager, http.StatusForbidden)
	do(http.MethodPost, "/chats/2/summary/generate", "", manager, http.StatusForbidden)
	do(http.MethodGet, "/chats/2/messages", "", manager, http.StatusForbidden)
	if messageRepo.calls != 0 || len(audit.reads) != 0 {
		t.Fatal("denied requests reached history or audit storage")
	}
	do(http.MethodGet, "/chats/2/messages?company_id=90", "", owner, http.StatusOK)
	do(http.MethodGet, "/chats/1/messages", "", manager, http.StatusOK)
	if len(audit.reads) != 2 ||
		audit.reads[0] != [3]int64{authCompanyID, authRepo.owner.ID, 2} ||
		audit.reads[1] != [3]int64{authCompanyID, authRepo.manager.ID, 1} {
		t.Fatalf("unexpected audit rows: %v", audit.reads)
	}
	audit.err = errors.New("audit unavailable")
	do(http.MethodGet, "/chats/1/messages", "", manager, http.StatusInternalServerError)

	do(http.MethodPost, "/employees?company_id=90", `{"name":"New Employee","company_id":"ignored"}`, owner, http.StatusCreated)
	if employees.created.CompanyID != authCompanyID {
		t.Fatalf("employee used client company: %d", employees.created.CompanyID)
	}
}

func TestDevInvalidBodyIDsDoNotFallbackHTTP(t *testing.T) {
	router := setupTestRouter(handler.New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil))
	for _, tc := range []struct{ path, body string }{
		{"/employees", `{"name":"Example","company_id":0}`},
		{"/accounts", `{"phone":"+10000000000","company_id":-1}`},
		{"/accounts", `{"phone":"+10000000000","employee_id":0}`},
		{"/accounts", `{"phone":"+10000000000","employee_id":-1}`},
	} {
		assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, tc.path, tc.body, ""), http.StatusBadRequest)
	}
}
