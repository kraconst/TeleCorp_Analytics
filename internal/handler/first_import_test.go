package handler_test

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type firstImportHTTPStub struct {
	err       error
	companyID int64
	accountID int64
	retried   bool
}

func (s *firstImportHTTPStub) SyncAccount(context.Context, int64, int64) (usecase.SyncResult, error) {
	return usecase.SyncResult{}, s.err
}

func (s *firstImportHTTPStub) GetFirstImport(_ context.Context, companyID, accountID int64) (domain.FirstImport, error) {
	s.companyID, s.accountID, s.retried = companyID, accountID, false
	return domain.FirstImport{
		Status: domain.FirstImportSucceeded, CompanyID: companyID, AccountID: accountID, NewChats: 2, NewMessages: 3,
	}, s.err
}

func (s *firstImportHTTPStub) RetryFirstImport(_ context.Context, companyID, accountID int64) (domain.FirstImport, error) {
	s.companyID, s.accountID, s.retried = companyID, accountID, true
	return domain.FirstImport{Status: domain.FirstImportQueued, CompanyID: companyID, AccountID: accountID}, s.err
}

func TestFirstImportHTTPRequiresAuthenticatedOwnerAndScopesCompany(t *testing.T) {
	h, repo := newProofHTTPHandler(t, false, io.Discard)
	stub := &firstImportHTTPStub{}
	h.SetAccountSync(stub)
	router := h.InitRoutes()
	owner := authTestLogin(t, router, repo.owner.Email)
	manager := authTestLogin(t, router, repo.manager.Email)
	const path = "/accounts/17/first-import"
	assertAuthStatus(t, authHTTPRequest(router, http.MethodGet, path, "", ""), http.StatusUnauthorized)
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path+"/retry", "", "", "Bearer "+manager), http.StatusForbidden)
	assertAuthStatus(t, authHTTPRequest(router, http.MethodGet, "/accounts/not-an-id/first-import", "", "", "Bearer "+owner), http.StatusBadRequest)
	status := authHTTPRequest(router, http.MethodGet, path+"?company_id=999", "", "", "Bearer "+owner)
	assertAuthStatus(t, status, http.StatusOK)
	if report := decodeAuthResponse[domain.FirstImport](t, status); report.Status != domain.FirstImportSucceeded || report.NewChats != 2 || report.NewMessages != 3 ||
		stub.companyID != authCompanyID || stub.accountID != 17 || stub.retried || status.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("first import status lost scope, progress, or cache policy")
	}
	retry := authHTTPRequest(router, http.MethodPost, path+"/retry?company_id=999", "", "", "Bearer "+owner)
	assertAuthStatus(t, retry, http.StatusAccepted)
	if report := decodeAuthResponse[domain.FirstImport](t, retry); report.Status != domain.FirstImportQueued || !stub.retried ||
		stub.companyID != authCompanyID || stub.accountID != 17 {
		t.Fatal("retry did not queue the owner's account")
	}
	stub.err = domain.ErrNotFound
	assertAuthStatus(t, authHTTPRequest(router, http.MethodGet, path, "", "", "Bearer "+owner), http.StatusNotFound)
	stub.err = domain.ErrConflict
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path+"/retry", "", "", "Bearer "+owner), http.StatusConflict)

	unconfigured, _ := newProofHTTPHandler(t, true, io.Discard)
	assertAuthStatus(t, authHTTPRequest(unconfigured.InitRoutes(), http.MethodGet, path, "", "", "Bearer "+owner), http.StatusServiceUnavailable)
}
