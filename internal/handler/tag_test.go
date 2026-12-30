package handler_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/usecase"
)

type tagHTTPRepo struct {
	*handlerMockChatRepo
	tags      map[int64]domain.Tag
	assigned  map[[2]int64]bool
	deleteErr error
}

func (r *tagHTTPRepo) ListTags(_ context.Context, companyID int64) ([]domain.Tag, error) {
	var found []domain.Tag
	for _, tag := range r.tags {
		if tag.CompanyID == companyID {
			found = append(found, tag)
		}
	}
	return found, nil
}

func (r *tagHTTPRepo) CreateTag(_ context.Context, tag domain.Tag) (*domain.Tag, error) {
	for _, existing := range r.tags {
		if existing.CompanyID == tag.CompanyID && existing.Slug == tag.Slug {
			return nil, domain.ErrConflict
		}
	}
	tag.ID = 1
	r.tags[tag.ID] = tag
	return &tag, nil
}

func (r *tagHTTPRepo) UpdateTag(_ context.Context, companyID, id int64, patch domain.TagPatch) (*domain.Tag, error) {
	tag, found := r.tags[id]
	if !found || tag.CompanyID != companyID {
		return nil, domain.ErrNotFound
	}
	if patch.Name != nil {
		tag.Name = *patch.Name
	}
	if patch.Color != nil {
		tag.Color = *patch.Color
	}
	r.tags[id] = tag
	return &tag, nil
}

func (r *tagHTTPRepo) DeleteTag(_ context.Context, companyID, id int64) error {
	tag, found := r.tags[id]
	if !found || tag.CompanyID != companyID {
		return domain.ErrNotFound
	}
	if r.deleteErr != nil {
		return r.deleteErr
	}
	delete(r.tags, id)
	return nil
}

func (r *tagHTTPRepo) AttachTag(_ context.Context, companyID, chatID, tagID int64) error {
	tag, found := r.tags[tagID]
	if !found || tag.CompanyID != companyID {
		return domain.ErrNotFound
	}
	r.assigned[[2]int64{chatID, tagID}] = true
	return nil
}

func (r *tagHTTPRepo) DetachTag(_ context.Context, companyID, chatID, tagID int64) error {
	tag, found := r.tags[tagID]
	if !found || tag.CompanyID != companyID {
		return domain.ErrNotFound
	}
	delete(r.assigned, [2]int64{chatID, tagID})
	return nil
}

func (r *tagHTTPRepo) ListChatTags(_ context.Context, companyID, chatID int64) ([]domain.Tag, error) {
	var tags []domain.Tag
	for key := range r.assigned {
		if tag, ok := r.tags[key[1]]; ok && key[0] == chatID && tag.CompanyID == companyID {
			tags = append(tags, tag)
		}
	}
	return tags, nil
}

func TestManualTagRoutesHTTP(t *testing.T) {
	authRepo := authTestUsers(t)
	employee := *authRepo.manager.EmployeeID
	accounts := rbacAccountRepo{accounts: []domain.Account{
		{ID: 1, CompanyID: authCompanyID, EmployeeID: employee},
		{ID: 2, CompanyID: authCompanyID, EmployeeID: employee + 1},
		{ID: 3, CompanyID: 99, EmployeeID: employee},
	}}
	repo := &tagHTTPRepo{
		handlerMockChatRepo: &handlerMockChatRepo{getByIDFn: func(_ context.Context, id int64) (*domain.Chat, error) {
			return &domain.Chat{ID: id, AccountID: id}, nil
		}},
		tags:     map[int64]domain.Tag{9: {ID: 9, CompanyID: 99, Name: "Other company"}},
		assigned: make(map[[2]int64]bool),
	}
	var gotFilter domain.ChatFilter
	repo.listByFilterFn = func(_ context.Context, filter domain.ChatFilter) ([]domain.Chat, error) {
		gotFilter = filter
		return []domain.Chat{{ID: 1, AccountID: 1}}, nil
	}
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	chatUC := usecase.NewChatUsecase(repo, nil, nil, accounts)
	h := handler.New(nil, nil, nil, nil, chatUC, nil, nil, nil, nil, nil)
	h.SetAuth(usecase.NewAuthUsecase(authRepo, httpAuthCompanyRepo{auth: authRepo}, jwt), true, nil)
	router := setupTestRouter(h)
	owner := "Bearer " + authTestLogin(t, router, authRepo.owner.Email)
	manager := "Bearer " + authTestLogin(t, router, authRepo.manager.Email)
	requireBody := func(method, path, body, bearer string, status int, contains string) {
		t.Helper()
		res := authHTTPRequest(router, method, path, body, "", bearer)
		assertAuthStatus(t, res, status)
		if contains != "" && !strings.Contains(res.Body.String(), contains) {
			t.Fatalf("%s %s missing %q in %s", method, path, contains, res.Body)
		}
	}

	requireBody(http.MethodGet, "/tags", "", "", http.StatusUnauthorized, "")
	requireBody(http.MethodGet, "/tags?company_id=99", "", manager, http.StatusOK, "[]")
	requireBody(http.MethodPost, "/tags", `{"name":"VIP"}`, manager, http.StatusForbidden, "")
	requireBody(http.MethodPost, "/tags", "{", owner, http.StatusBadRequest, "")
	requireBody(http.MethodPost, "/tags?company_id=99", `{"name":"VIP"}`, owner, http.StatusCreated, `"slug":"vip"`)
	requireBody(http.MethodPost, "/tags", `{"name":"VIP"}`, owner, http.StatusConflict, "")
	requireBody(http.MethodGet, "/tags", "", manager, http.StatusOK, `"name":"VIP"`)
	requireBody(http.MethodPatch, "/tags/1", `{"name":"Important"}`, manager, http.StatusForbidden, "")
	requireBody(http.MethodPatch, "/tags/0", `{"name":"Important"}`, owner, http.StatusBadRequest, "")
	requireBody(http.MethodPatch, "/tags/9", `{"name":"Important"}`, owner, http.StatusNotFound, "")
	requireBody(http.MethodPatch, "/tags/1", `{"name":"Important"}`, owner, http.StatusOK, `"slug":"vip"`)
	requireBody(http.MethodPut, "/chats/1/tags/0", "", manager, http.StatusBadRequest, "")
	requireBody(http.MethodPut, "/chats/2/tags/1", "", manager, http.StatusForbidden, "")
	requireBody(http.MethodPut, "/chats/3/tags/1", "", manager, http.StatusNotFound, "")
	requireBody(http.MethodPut, "/chats/1/tags/9", "", manager, http.StatusNotFound, "")
	requireBody(http.MethodPut, "/chats/1/tags/1", "", manager, http.StatusOK, `"status":"attached"`)
	requireBody(http.MethodPut, "/chats/1/tags/1", "", manager, http.StatusOK, `"status":"attached"`)
	requireBody(http.MethodGet, "/chats/1", "", manager, http.StatusOK, `"name":"Important"`)
	requireBody(http.MethodDelete, "/chats/1/tags/1", "", manager, http.StatusOK, `"status":"detached"`)
	requireBody(http.MethodDelete, "/chats/1/tags/1", "", manager, http.StatusOK, `"status":"detached"`)
	requireBody(http.MethodGet, "/chats/1", "", manager, http.StatusOK, `"tags":[]`)
	requireBody(http.MethodGet, "/chats?tag=VIP,new&tag=vip&exclude_tag=old", "", owner, http.StatusOK, `"tags":[]`)
	if !slices.Equal(gotFilter.Tags, []string{"vip", "new"}) || !slices.Equal(gotFilter.ExcludeTags, []string{"old"}) {
		t.Fatalf("unexpected tag filter: %+v", gotFilter)
	}
	requireBody(http.MethodGet, "/chats?tag=bad%20slug", "", owner, http.StatusBadRequest, "")
	requireBody(http.MethodDelete, "/tags/1", "", manager, http.StatusForbidden, "")
	requireBody(http.MethodDelete, "/tags/9", "", owner, http.StatusNotFound, "")
	repo.deleteErr = domain.ErrConflict
	requireBody(http.MethodDelete, "/tags/1", "", owner, http.StatusConflict, `"error":"resource conflict"`)
	repo.deleteErr = nil
	requireBody(http.MethodDelete, "/tags/1", "", owner, http.StatusOK, `"status":"deleted"`)
}

func TestDemoChatTagFiltersHTTP(t *testing.T) {
	router := setupTestRouter(handler.New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil))
	for _, tc := range []struct {
		path     string
		status   int
		contains string
	}{
		{"/chats?tag=absent", http.StatusOK, "[]"},
		{"/chats?tag=&exclude_tag=absent", http.StatusOK, `"tags":[]`},
		{"/chats?exclude_tag=bad%20slug", http.StatusBadRequest, "invalid tag slug"},
		{"/chats/1", http.StatusOK, `"tags":[]`},
		{"/chats/1?company_id=99", http.StatusNotFound, "chat not found"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			res := authHTTPRequest(router, http.MethodGet, tc.path, "", "")
			assertAuthStatus(t, res, tc.status)
			if !strings.Contains(res.Body.String(), tc.contains) {
				t.Fatalf("missing %q in %s", tc.contains, res.Body)
			}
		})
	}
}

type tagLimitHTTPCompanyRepo struct {
	*rbacCompanyRepo
	patch domain.CompanyPatch
}

func (r *tagLimitHTTPCompanyRepo) Update(ctx context.Context, id int64, patch domain.CompanyPatch) (*domain.Company, error) {
	r.patch = patch
	company, err := r.rbacCompanyRepo.Update(ctx, id, patch)
	if err != nil {
		return nil, err
	}
	if patch.MaxTagsPerCompany != nil {
		company.MaxTagsPerCompany = *patch.MaxTagsPerCompany
	}
	if patch.MaxTagsPerChat != nil {
		company.MaxTagsPerChat = *patch.MaxTagsPerChat
	}
	return company, nil
}

func TestUpdateCompanyTagLimitsHTTP(t *testing.T) {
	repo := &tagLimitHTTPCompanyRepo{rbacCompanyRepo: &rbacCompanyRepo{
		companies: map[int64]domain.Company{1: {ID: 1}},
	}}
	companyUC := usecase.NewCompanyUsecase(repo)
	router := setupTestRouter(handler.New(nil, nil, nil, nil, nil, nil, nil, companyUC, nil, nil))
	res := authHTTPRequest(router, http.MethodPatch, "/companies/1", `{"max_tags_per_company":100,"max_tags_per_chat":30}`, "")
	assertAuthStatus(t, res, http.StatusOK)
	out := decodeAuthResponse[domain.Company](t, res)
	if repo.patch.MaxTagsPerCompany == nil || repo.patch.MaxTagsPerChat == nil || out.MaxTagsPerCompany != 100 || out.MaxTagsPerChat != 30 {
		t.Fatalf("tag limits lost during update: %+v", out)
	}
	res = authHTTPRequest(router, http.MethodPatch, "/companies/1", `{"max_tags_per_chat":101}`, "")
	assertAuthStatus(t, res, http.StatusBadRequest)
}
