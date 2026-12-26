package usecase_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type tagRepositoryStub struct {
	*mockChatRepo
	usecase.TagRepository
	createTag  func(domain.Tag) (*domain.Tag, error)
	updateTag  func(int64, int64, domain.TagPatch) (*domain.Tag, error)
	attachTag  func(int64, int64, int64) error
	detachTag  func(int64, int64, int64) error
	detailTags func(int64, int64) ([]domain.Tag, error)
}

func (s *tagRepositoryStub) CreateTag(_ context.Context, tag domain.Tag) (*domain.Tag, error) {
	return s.createTag(tag)
}

func (s *tagRepositoryStub) ListTags(_ context.Context, _ int64) ([]domain.Tag, error) {
	return nil, nil
}

func (s *tagRepositoryStub) UpdateTag(_ context.Context, companyID, tagID int64, patch domain.TagPatch) (*domain.Tag, error) {
	return s.updateTag(companyID, tagID, patch)
}

func (s *tagRepositoryStub) AttachTag(_ context.Context, companyID, chatID, tagID int64) error {
	return s.attachTag(companyID, chatID, tagID)
}

func (s *tagRepositoryStub) DetachTag(_ context.Context, companyID, chatID, tagID int64) error {
	return s.detachTag(companyID, chatID, tagID)
}

func (s *tagRepositoryStub) ListChatTags(_ context.Context, companyID, chatID int64) ([]domain.Tag, error) {
	return s.detailTags(companyID, chatID)
}

func TestChatTagCatalogValidatesAndRestrictsWrites(t *testing.T) {
	const companyID int64 = 8
	employeeID := int64(4)
	owner := domain.WithAuthClaims(t.Context(), domain.AuthClaims{CompanyID: companyID, Role: domain.RoleOwner})
	manager := domain.WithAuthClaims(t.Context(), domain.AuthClaims{CompanyID: companyID, Role: domain.RoleManager, EmployeeID: &employeeID})
	repo := &tagRepositoryStub{
		createTag: func(tag domain.Tag) (*domain.Tag, error) {
			if tag.CompanyID != companyID || tag.Name != "Ждём — счёт 42" || tag.Slug != "ждём-счёт-42" || tag.Color != domain.TagColorSlate {
				t.Fatalf("unexpected normalized tag: %+v", tag)
			}
			tag.ID = 10
			return &tag, nil
		},
		updateTag: func(company, id int64, patch domain.TagPatch) (*domain.Tag, error) {
			if company != companyID || id != 10 || patch.Name == nil || *patch.Name != "Счёт отправлен" {
				t.Fatalf("unexpected tag update: company=%d tag=%d patch=%+v", company, id, patch)
			}
			return nil, domain.ErrNotFound
		},
	}
	uc := usecase.NewChatUsecase(repo, nil, nil, nil)

	created, err := uc.CreateTag(owner, companyID, " Ждём — счёт 42 ", "", "")
	if err != nil || created == nil || created.ID != 10 {
		t.Fatalf("create tag: %+v, %v", created, err)
	}
	if _, err := uc.CreateTag(owner, companyID, "Имя", "invalid--slug", ""); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("malformed slug: %v", err)
	}
	if _, err := uc.CreateTag(owner, companyID, strings.Repeat("а", 65), "", ""); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("overlong Unicode name: %v", err)
	}
	if _, err := uc.CreateTag(manager, companyID, "Запрет", "", ""); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("manager catalog write: %v", err)
	}
	if err := uc.DeleteTag(owner, 99, 10); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("foreign catalog write: %v", err)
	}
	if tags, err := uc.ListTags(manager, companyID); err != nil || tags == nil || len(tags) != 0 {
		t.Fatalf("manager catalog read: %+v, %v", tags, err)
	}
	if _, err := uc.UpdateTag(owner, companyID, 10, domain.TagPatch{Name: strPtr(" Счёт отправлен ")}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing tag update: %v", err)
	}
	if _, err := uc.UpdateTag(owner, companyID, 10, domain.TagPatch{}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("empty tag patch: %v", err)
	}
}

func TestCreateTagReservesPersonalNameAndSlug(t *testing.T) {
	const companyID int64 = 8
	owner := domain.WithAuthClaims(t.Context(), domain.AuthClaims{CompanyID: companyID, Role: domain.RoleOwner})
	calls := 0
	repo := &tagRepositoryStub{
		createTag: func(tag domain.Tag) (*domain.Tag, error) {
			calls++
			return &tag, nil
		},
	}
	uc := usecase.NewChatUsecase(repo, nil, nil, nil)
	for _, tc := range []struct{ name, slug string }{
		{"Личный чат", "vip"},
		{"  ЛИЧНЫЙ   чат  ", "vip"},
		{"VIP", " ЛИЧНЫЙ-ЧАТ "},
	} {
		if _, err := uc.CreateTag(owner, companyID, tc.name, tc.slug, ""); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("create tag %+v: expected ErrValidation, got %v", tc, err)
		}
	}
	if calls != 0 {
		t.Fatalf("invalid personal identity reached storage %d times", calls)
	}
	for _, slug := range []string{"", " ЛИЧНЫЙ-ЧАТ "} {
		created, err := uc.CreateTag(owner, companyID, "Личный чат", slug, "")
		if err != nil || created == nil || created.Slug != domain.PersonalChatTagSlug {
			t.Fatalf("create personal tag with slug %q: %+v, %v", slug, created, err)
		}
	}
}

func TestChatTagAssignmentChecksManagerAndPreservesIdempotence(t *testing.T) {
	const companyID, chatID, tagID int64 = 8, 12, 16
	employeeID := int64(20)
	ctx := domain.WithAuthClaims(t.Context(), domain.AuthClaims{CompanyID: companyID, Role: domain.RoleManager, EmployeeID: &employeeID})
	assignedEmployee := employeeID
	var attachments, removals int
	accounts := &mockAccountRepoForChat{
		getByIDFn: func(_ context.Context, id int64) (*domain.Account, error) {
			return &domain.Account{ID: id, CompanyID: companyID, EmployeeID: assignedEmployee}, nil
		},
	}
	repo := &tagRepositoryStub{
		mockChatRepo: &mockChatRepo{
			getByIDFn: func(_ context.Context, id int64) (*domain.Chat, error) {
				return &domain.Chat{ID: id, AccountID: 11}, nil
			},
		},
		attachTag: func(company, chat, tag int64) error {
			if company != companyID || chat != chatID || tag != tagID {
				t.Fatalf("unexpected attach identifiers: %d %d %d", company, chat, tag)
			}
			attachments++
			return nil
		},
		detachTag: func(company, chat, tag int64) error {
			if company != companyID || chat != chatID || tag != tagID {
				t.Fatalf("unexpected detach identifiers: %d %d %d", company, chat, tag)
			}
			removals++
			return nil
		},
		detailTags: func(company, chat int64) ([]domain.Tag, error) {
			if company != companyID || chat != chatID {
				t.Fatalf("unexpected detail identifiers: %d %d", company, chat)
			}
			return []domain.Tag{{ID: tagID}}, nil
		},
	}
	uc := usecase.NewChatUsecase(repo, nil, nil, accounts)

	for range 2 {
		if err := uc.AttachTag(ctx, companyID, chatID, tagID); err != nil {
			t.Fatalf("attach: %v", err)
		}
		if err := uc.DetachTag(ctx, companyID, chatID, tagID); err != nil {
			t.Fatalf("detach: %v", err)
		}
	}
	details, err := uc.GetDetails(ctx, companyID, chatID)
	if err != nil || len(details.Tags) != 1 || details.Tags[0].ID != tagID {
		t.Fatalf("chat details: %+v, %v", details, err)
	}

	assignedEmployee++
	if err := uc.AttachTag(ctx, companyID, chatID, tagID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("another manager's chat: %v", err)
	}
	if err := uc.DetachTag(ctx, companyID+1, chatID, tagID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("another company's chat: %v", err)
	}
	if attachments != 2 || removals != 2 {
		t.Fatalf("repository called for forbidden mutation: %d attaches, %d detaches", attachments, removals)
	}
}

func TestChatTagFiltersNormalizeAndPreserveEmptyArray(t *testing.T) {
	calls := 0
	repo := &mockChatRepo{
		listByFilterFn: func(_ context.Context, filter domain.ChatFilter) ([]domain.Chat, error) {
			calls++
			if !slices.Equal(filter.Tags, []string{"важно", "клиент_vip"}) ||
				!slices.Equal(filter.ExcludeTags, []string{"архив"}) {
				t.Fatalf("unexpected tag filters: %+v", filter)
			}
			return []domain.Chat{{ID: 44}}, nil
		},
	}
	uc := usecase.NewChatUsecase(repo, nil, nil, nil)
	chats, err := uc.ListByFilter(t.Context(), domain.ChatFilter{
		CompanyID:   8,
		Tags:        []string{" ВАЖНО, клиент_VIP ", "важно"},
		ExcludeTags: []string{"", " АРХИВ"},
	})
	if err != nil || len(chats) != 1 || chats[0].Tags == nil || len(chats[0].Tags) != 0 {
		t.Fatalf("unexpected chats: %+v, %v", chats, err)
	}
	for _, bad := range []string{"invalid--slug", strings.Repeat("a,", 100) + "b"} {
		if _, err := uc.ListByFilter(t.Context(), domain.ChatFilter{CompanyID: 8, Tags: []string{bad}}); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("invalid tag filter returned %v", err)
		}
	}
	if calls != 1 {
		t.Fatalf("repository called for invalid filter: %d total calls", calls)
	}
}

func TestCompanyUpdateTagLimits(t *testing.T) {
	const companyID int64 = 8
	repo := &companyRepoStub{}
	uc := usecase.NewCompanyUsecase(repo)
	perCompany, perChat := 270, 31
	if _, err := uc.Update(t.Context(), companyID, domain.CompanyPatch{
		MaxTagsPerCompany: &perCompany,
		MaxTagsPerChat:    &perChat,
	}); err != nil {
		t.Fatalf("limits-only patch: %v", err)
	}
	if repo.updatedID != companyID || *repo.updatedPatch.MaxTagsPerCompany != perCompany || *repo.updatedPatch.MaxTagsPerChat != perChat {
		t.Fatalf("unexpected repository update: %+v", repo.updatedPatch)
	}
	belowMinimum, aboveCompany, aboveChat := 0, domain.MaxTagsPerCompanyLimit+1, domain.MaxTagsPerChatLimit+1
	for _, patch := range []domain.CompanyPatch{
		{MaxTagsPerCompany: &belowMinimum},
		{MaxTagsPerCompany: &aboveCompany},
		{MaxTagsPerChat: &belowMinimum},
		{MaxTagsPerChat: &aboveChat},
	} {
		if _, err := uc.Update(t.Context(), companyID, patch); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("invalid tag limits: %v", err)
		}
	}
}
