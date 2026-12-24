package handler_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/usecase"
)

type alertRuleHTTPRepo struct {
	alertHandlerRepoStub
	rules  map[int64]domain.AlertRule
	nextID int64
}

func (r *alertRuleHTTPRepo) ListAlertRules(_ context.Context, companyID int64) ([]domain.AlertRule, error) {
	var rules []domain.AlertRule
	for _, rule := range r.rules {
		if rule.CompanyID == companyID {
			rules = append(rules, rule)
		}
	}
	return rules, nil
}

func (r *alertRuleHTTPRepo) CreateAlertRule(_ context.Context, rule domain.AlertRule) (*domain.AlertRule, error) {
	for _, existing := range r.rules {
		if existing.CompanyID == rule.CompanyID && existing.Name == rule.Name {
			return nil, domain.ErrConflict
		}
	}
	r.nextID++
	rule.ID = r.nextID
	rule.Revision = 1
	r.rules[rule.ID] = rule
	return &rule, nil
}

func (r *alertRuleHTTPRepo) UpdateAlertRule(_ context.Context, companyID, id int64, patch domain.AlertRulePatch) (*domain.AlertRule, error) {
	rule, ok := r.rules[id]
	if !ok || rule.CompanyID != companyID {
		return nil, domain.ErrNotFound
	}
	if patch.Name != nil {
		rule.Name = *patch.Name
	}
	if patch.Condition != nil {
		rule.Condition = *patch.Condition
	}
	if patch.IsActive != nil {
		rule.IsActive = *patch.IsActive
	}
	r.rules[id] = rule
	return &rule, nil
}

func (r *alertRuleHTTPRepo) DeleteAlertRule(_ context.Context, companyID, id int64) error {
	rule, ok := r.rules[id]
	if !ok || rule.CompanyID != companyID {
		return domain.ErrNotFound
	}
	delete(r.rules, id)
	return nil
}

func (*alertRuleHTTPRepo) CreateCustomAlert(context.Context, int64, int64, domain.CustomAlertMatch) (int64, error) {
	return 0, domain.ErrUnavailable
}

func TestAlertRuleRoutesHTTP(t *testing.T) {
	repo := &alertRuleHTTPRepo{rules: map[int64]domain.AlertRule{8: {ID: 8, CompanyID: 99, Name: "Foreign rule"}}}
	authRepo := authTestUsers(t)
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h := handler.New(nil, nil, nil, nil, nil, nil, usecase.NewAlertUsecase(repo, nil, nil), nil, nil, nil)
	h.SetAuth(usecase.NewAuthUsecase(authRepo, httpAuthCompanyRepo{auth: authRepo}, jwt), true, nil)
	router := setupTestRouter(h)
	owner := "Bearer " + authTestLogin(t, router, authRepo.owner.Email)
	manager := "Bearer " + authTestLogin(t, router, authRepo.manager.Email)

	check := func(method, path, body, bearer string, status int, expected ...string) {
		t.Helper()
		res := authHTTPRequest(router, method, path, body, "", bearer)
		assertAuthStatus(t, res, status)
		for _, value := range expected {
			if !strings.Contains(res.Body.String(), value) {
				t.Fatalf("%s %s should contain %q, got %s", method, path, value, res.Body)
			}
		}
		if strings.Contains(res.Body.String(), "Foreign rule") || strings.Contains(res.Body.String(), `"revision"`) {
			t.Fatalf("%s %s exposed unexpected information: %s", method, path, res.Body)
		}
	}

	check(http.MethodGet, "/alert-rules", "", "", http.StatusUnauthorized)
	check(http.MethodGet, "/alert-rules", "", manager, http.StatusForbidden)
	check(http.MethodGet, "/alert-rules?company_id=99", "", owner, http.StatusOK, "[]")
	check(http.MethodPost, "/alert-rules", "{", owner, http.StatusBadRequest)
	check(http.MethodPost, "/alert-rules", `{"name":"Returns","condition":"no"}`, owner, http.StatusBadRequest)
	check(http.MethodPost, "/alert-rules", `{"name":"Returns","condition":"Customer asks for refund"}`, manager, http.StatusForbidden)
	check(http.MethodPost, "/alert-rules?company_id=99", `{"name":"Returns","condition":"Customer asks for refund"}`, owner, http.StatusCreated, `"id":1`, `"is_active":true`)
	check(http.MethodPost, "/alert-rules", `{"name":"Returns","condition":"Customer asks for refund"}`, owner, http.StatusConflict)
	check(http.MethodPost, "/alert-rules", `{"name":"Discount","condition":"Customer asks for discount","is_active":false}`, owner, http.StatusCreated, `"id":2`, `"is_active":false`)
	check(http.MethodGet, "/alert-rules", "", owner, http.StatusOK, `"name":"Returns"`, `"name":"Discount"`)
	if repo.rules[1].CompanyID != authCompanyID || repo.rules[2].CompanyID != authCompanyID {
		t.Fatalf("authenticated tenant lost: %+v", repo.rules)
	}

	check(http.MethodPatch, "/alert-rules/1", `{"is_active":false}`, manager, http.StatusForbidden)
	check(http.MethodPatch, "/alert-rules/0", `{"is_active":false}`, owner, http.StatusBadRequest)
	check(http.MethodPatch, "/alert-rules/1", `{}`, owner, http.StatusBadRequest)
	check(http.MethodPatch, "/alert-rules/8", `{"is_active":false}`, owner, http.StatusNotFound)
	check(http.MethodPatch, "/alert-rules/1", `{"is_active":false,"condition":"Customer confirmed the return"}`, owner, http.StatusOK, `"is_active":false`, `"condition":"Customer confirmed the return"`)
	check(http.MethodDelete, "/alert-rules/1", "", manager, http.StatusForbidden)
	check(http.MethodDelete, "/alert-rules/8", "", owner, http.StatusNotFound)
	check(http.MethodDelete, "/alert-rules/1", "", owner, http.StatusOK, `"status":"deleted"`)
	check(http.MethodDelete, "/alert-rules/1", "", owner, http.StatusNotFound)
}

func TestCustomAlertHTTPFiltersAndSnapshots(t *testing.T) {
	authRepo := authTestUsers(t)
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	service := usecase.NewAlertUsecase(alertHandlerRepoStub{
		listByCompany: func(ctx context.Context, companyID int64, filter domain.AlertFilter) ([]domain.Alert, error) {
			calls++
			employee, err := domain.ManagerEmployee(ctx, companyID)
			if err != nil || employee == nil || *employee != *authRepo.manager.EmployeeID || companyID != authCompanyID {
				t.Fatalf("missing manager scope: company=%d employee=%v err=%v", companyID, employee, err)
			}
			if filter.Type == nil || *filter.Type != domain.AlertTypeCustom || filter.RuleID == nil || *filter.RuleID != 42 ||
				filter.Resolved != domain.AlertResolvedAll {
				t.Fatalf("unexpected filter: %+v", filter)
			}
			return []domain.Alert{{ID: 1, CompanyID: companyID, ChatID: 2, Type: *filter.Type, RuleID: filter.RuleID,
				RuleName: "Returns", RuleCondition: "Customer asks for refund"}}, nil
		},
	}, nil, nil)
	h := handler.New(nil, nil, nil, nil, nil, nil, service, nil, nil, nil)
	h.SetAuth(usecase.NewAuthUsecase(authRepo, httpAuthCompanyRepo{auth: authRepo}, jwt), true, nil)
	router := setupTestRouter(h)
	manager := "Bearer " + authTestLogin(t, router, authRepo.manager.Email)
	res := authHTTPRequest(router, http.MethodGet, "/alerts?type=custom&rule_id=42&resolved=all&company_id=99", "", "", manager)
	assertAuthStatus(t, res, http.StatusOK)
	rows := decodeAuthResponse[[]domain.Alert](t, res)
	if len(rows) != 1 || rows[0].RuleID == nil || *rows[0].RuleID != 42 || rows[0].RuleName != "Returns" || rows[0].RuleCondition != "Customer asks for refund" {
		t.Fatalf("unexpected response: %s", res.Body)
	}
	for _, value := range []string{"", "0", "-1", "abc", "9223372036854775808", "42&rule_id=17"} {
		res := authHTTPRequest(router, http.MethodGet, "/alerts?rule_id="+value, "", "", manager)
		assertAuthStatus(t, res, http.StatusBadRequest)
	}
	if calls != 1 {
		t.Fatalf("invalid filter reached storage: %d calls", calls)
	}
	res = alertRequest(alertTestRouter(nil), http.MethodGet, "/alerts?rule_id=42")
	if res.Code != http.StatusOK || res.Body.String() != "[]" {
		t.Fatalf("unexpected demonstration response: %d %s", res.Code, res.Body)
	}
}
