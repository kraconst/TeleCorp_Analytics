package handler_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/usecase"
)

type employeeDeactivationRepo struct {
	usecase.EmployeeRepository
	companyID  int64
	employeeID int64
	transfers  []domain.AccountTransfer
	calls      int
	err        error
}

func (r *employeeDeactivationRepo) Deactivate(_ context.Context, companyID, employeeID int64, transfers []domain.AccountTransfer) error {
	r.companyID = companyID
	r.employeeID = employeeID
	r.transfers = transfers
	r.calls++
	return r.err
}

func TestDeactivateEmployeeHTTP(t *testing.T) {
	const transfersBody = `{"transfers":[{"account_id":21,"employee_id":15},{"account_id":25,"employee_id":16}]}`
	tests := []struct {
		name          string
		path          string
		body          string
		repoError     error
		status        int
		wantCalls     int
		wantTransfers []domain.AccountTransfer
	}{
		{
			name: "transfers mapped to usecase", body: transfersBody,
			status: http.StatusOK, wantCalls: 1,
			wantTransfers: []domain.AccountTransfer{{AccountID: 21, EmployeeID: 15}, {AccountID: 25, EmployeeID: 16}},
		},
		{name: "legacy empty body", status: http.StatusOK, wantCalls: 1},
		{name: "invalid id", path: "/employees/0/deactivate?company_id=7", status: http.StatusBadRequest},
		{name: "malformed transfers", body: `{"transfers":`, status: http.StatusBadRequest},
		{name: "trailing JSON", body: transfersBody + `{}`, status: http.StatusBadRequest},
		{name: "null body", body: `null`, status: http.StatusBadRequest},
		{name: "invalid transfer", body: `{"transfers":[{"account_id":0,"employee_id":15}]}`, status: http.StatusBadRequest},
		{name: "incomplete plan", body: `{}`, repoError: domain.ErrConflict, status: http.StatusConflict, wantCalls: 1},
		{name: "outside tenant", repoError: domain.ErrNotFound, status: http.StatusNotFound, wantCalls: 1},
		{name: "forbidden", repoError: domain.ErrForbidden, status: http.StatusForbidden, wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &employeeDeactivationRepo{err: tt.repoError}
			h := handler.New(nil, usecase.NewEmployeeUsecase(repo), nil, nil, nil, nil, nil, nil, nil, nil)
			path := tt.path
			if path == "" {
				path = "/employees/12/deactivate?company_id=7"
			}
			res := authHTTPRequest(h.InitRoutes(), http.MethodPost, path, tt.body, "")
			if res.Code != tt.status {
				t.Fatalf("response = %d %s, want %d", res.Code, res.Body, tt.status)
			}
			if repo.calls != tt.wantCalls {
				t.Fatalf("storage calls = %d, want %d", repo.calls, tt.wantCalls)
			}
			if repo.calls > 0 && (repo.companyID != 7 || repo.employeeID != 12) {
				t.Fatalf("storage scope = company %d employee %d, want company 7 employee 12", repo.companyID, repo.employeeID)
			}
			if !slices.Equal(repo.transfers, tt.wantTransfers) {
				t.Fatalf("storage transfers = %+v, want %+v", repo.transfers, tt.wantTransfers)
			}
			if tt.status == http.StatusOK && res.Body.String() != `{"status":"deactivated"}` {
				t.Fatalf("unexpected response: %s", res.Body)
			}
		})
	}
}
