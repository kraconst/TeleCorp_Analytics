package handler_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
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
		{http.MethodPatch, "/companies/1"},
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

type rbacCompanyRepo struct {
	usecase.CompanyRepository
	companies map[int64]domain.Company
}

func (r *rbacCompanyRepo) GetByID(_ context.Context, id int64) (*domain.Company, error) {
	comp, ok := r.companies[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &comp, nil
}

func (r *rbacCompanyRepo) Update(_ context.Context, id int64, patch domain.CompanyPatch) (*domain.Company, error) {
	comp, ok := r.companies[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	if patch.Name != nil {
		comp.Name = *patch.Name
	}
	if patch.Timezone != nil {
		comp.Timezone = *patch.Timezone
	}
	if patch.NoReplyThreshold != nil {
		comp.NoReplyThreshold = *patch.NoReplyThreshold
	}
	r.companies[id] = comp
	return &comp, nil
}

func TestRBACCompanyPatchAndAlertsHTTP(t *testing.T) {
	authRepo := authTestUsers(t)
	employeeID := *authRepo.manager.EmployeeID

	compRepo := &rbacCompanyRepo{
		companies: map[int64]domain.Company{
			authCompanyID: {
				ID:               authCompanyID,
				Name:             "Initial Corp",
				Timezone:         "UTC",
				NoReplyThreshold: 2 * time.Hour,
				CreatedAt:        time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
			},
		},
	}

	var lastAlertEmp *int64
	var lastAlertFilter domain.AlertFilter
	alertRepo := alertHandlerRepoStub{
		listByCompany: func(ctx context.Context, companyID int64, filter domain.AlertFilter) ([]domain.Alert, error) {
			if companyID != authCompanyID {
				t.Fatalf("unexpected alert companyID: %d", companyID)
			}
			emp, err := domain.ManagerEmployee(ctx, companyID)
			if err != nil {
				return nil, err
			}
			lastAlertEmp = emp
			lastAlertFilter = filter
			if emp != nil {
				return []domain.Alert{{ID: 11, CompanyID: companyID, ChatID: 1, Type: domain.AlertTypeComplaint}}, nil
			}
			return []domain.Alert{
				{ID: 11, CompanyID: companyID, ChatID: 1, Type: domain.AlertTypeComplaint},
				{ID: 12, CompanyID: companyID, ChatID: 2, Type: domain.AlertTypeComplaint},
			}, nil
		},
	}

	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	newRouter := func(authRequired bool) *gin.Engine {
		h := handler.New(
			nil, nil, nil, nil, nil, nil,
			usecase.NewAlertUsecase(alertRepo, nil, nil),
			usecase.NewCompanyUsecase(compRepo),
			nil, nil,
		)
		h.SetAuth(usecase.NewAuthUsecase(authRepo, httpAuthCompanyRepo{auth: authRepo}, jwt), authRequired, nil)
		return setupTestRouter(h)
	}

	router := newRouter(false)
	owner := "Bearer " + authTestLogin(t, router, authRepo.owner.Email)
	manager := "Bearer " + authTestLogin(t, router, authRepo.manager.Email)

	t.Run("PATCH /companies/:id owner same company succeeds", func(t *testing.T) {
		body := `{"name":"Updated Corp","timezone":"Europe/Moscow","no_reply_threshold":3600000000000}`
		res := authHTTPRequest(router, http.MethodPatch, "/companies/31", body, "", owner)
		assertAuthStatus(t, res, http.StatusOK)
		updated := decodeAuthResponse[domain.Company](t, res)
		if updated.ID != authCompanyID || updated.Name != "Updated Corp" || updated.Timezone != "Europe/Moscow" || updated.NoReplyThreshold != time.Hour {
			t.Fatalf("unexpected updated company: %+v", updated)
		}
	})

	t.Run("PATCH /companies/:id manager forbidden", func(t *testing.T) {
		res := authHTTPRequest(router, http.MethodPatch, "/companies/31", `{"name":"Nope"}`, "", manager)
		assertAuthStatus(t, res, http.StatusForbidden)
	})

	t.Run("PATCH /companies/:id owner other company forbidden", func(t *testing.T) {
		res := authHTTPRequest(router, http.MethodPatch, "/companies/90", `{"name":"Foreign"}`, "", owner)
		assertAuthStatus(t, res, http.StatusForbidden)
	})

	t.Run("PATCH /companies/:id invalid payloads and path id return 400", func(t *testing.T) {
		for _, tc := range []struct{ path, body string }{
			{"/companies/0", `{"name":"Valid"}`},
			{"/companies/abc", `{"name":"Valid"}`},
			{"/companies/31", `{}`},
			{"/companies/31", `{"name":"   "}`},
			{"/companies/31", `{"timezone":"Local"}`},
			{"/companies/31", `{"timezone":"Not/A_Zone"}`},
			{"/companies/31", `{"no_reply_threshold":-1}`},
			{"/companies/31", `{invalid`},
		} {
			res := authHTTPRequest(router, http.MethodPatch, tc.path, tc.body, "", owner)
			assertAuthStatus(t, res, http.StatusBadRequest)
		}
	})

	t.Run("PATCH /companies/:id missing company in dev mode returns 404", func(t *testing.T) {
		res := authHTTPRequest(router, http.MethodPatch, "/companies/999", `{"name":"Ghost"}`, "")
		assertAuthStatus(t, res, http.StatusNotFound)
	})

	t.Run("PATCH /companies/:id unauthenticated when AUTH_REQUIRED=true returns 401", func(t *testing.T) {
		strictRouter := newRouter(true)
		res := authHTTPRequest(strictRouter, http.MethodPatch, "/companies/31", `{"name":"NoAuth"}`, "")
		assertAuthStatus(t, res, http.StatusUnauthorized)
	})

	t.Run("GET /alerts?resolved=all&type=complaint scopes owner vs manager", func(t *testing.T) {
		ownerRes := authHTTPRequest(router, http.MethodGet, "/alerts?resolved=all&type=complaint", "", "", owner)
		assertAuthStatus(t, ownerRes, http.StatusOK)
		ownerAlerts := decodeAuthResponse[[]domain.Alert](t, ownerRes)
		if len(ownerAlerts) != 2 {
			t.Fatalf("expected 2 alerts for owner, got %+v", ownerAlerts)
		}
		if lastAlertEmp != nil {
			t.Fatalf("expected nil ManagerEmployee for owner, got %d", *lastAlertEmp)
		}
		if lastAlertFilter.Resolved != domain.AlertResolvedAll || lastAlertFilter.Type == nil || *lastAlertFilter.Type != domain.AlertTypeComplaint {
			t.Fatalf("unexpected owner alert filter: %+v", lastAlertFilter)
		}

		mgrRes := authHTTPRequest(router, http.MethodGet, "/alerts?resolved=all&type=complaint", "", "", manager)
		assertAuthStatus(t, mgrRes, http.StatusOK)
		mgrAlerts := decodeAuthResponse[[]domain.Alert](t, mgrRes)
		if len(mgrAlerts) != 1 || mgrAlerts[0].ID != 11 {
			t.Fatalf("expected 1 scoped alert for manager, got %+v", mgrAlerts)
		}
		if lastAlertEmp == nil || *lastAlertEmp != employeeID {
			t.Fatalf("expected ManagerEmployee=%d for manager, got %v", employeeID, lastAlertEmp)
		}
		if lastAlertFilter.Resolved != domain.AlertResolvedAll || lastAlertFilter.Type == nil || *lastAlertFilter.Type != domain.AlertTypeComplaint {
			t.Fatalf("unexpected manager alert filter: %+v", lastAlertFilter)
		}
	})
}
