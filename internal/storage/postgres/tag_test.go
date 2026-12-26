package postgres_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func applyTagMigration(t *testing.T, ctx context.Context, db *sqlx.DB, direction string) {
	t.Helper()
	path := filepath.Join("..", "..", "..", "migrations", "000016_chat_tags."+direction+".sql")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(raw)); err != nil {
		t.Fatalf("apply tag migration %s: %v", direction, err)
	}
}

func newTagTestDB(t *testing.T) (context.Context, *sqlx.DB) {
	t.Helper()
	ctx, db := newTelegramSyncTestDB(t)
	const fixture = `
		INSERT INTO employees (id, company_id, name, is_active) VALUES (3, 1, 'Another manager', true);
		INSERT INTO accounts (id, company_id, employee_id, phone, status) VALUES (15, 1, 3, '+10000000015', 'active');
		INSERT INTO contacts (id, company_id, telegram_user_id, name) VALUES
			(101, 1, 10001, 'Own client'), (102, 1, 10002, 'Other manager client'), (103, 2, 20001, 'Foreign client');
		INSERT INTO chats (id, account_id, contact_id, status, last_message_at) VALUES
			(301, 10, 101, 'negotiation', '2026-12-01T12:00:00Z'),
			(302, 15, 102, 'new_lead', '2026-12-02T12:00:00Z'),
			(303, 20, 103, 'negotiation', '2026-12-03T12:00:00Z');
	`
	if _, err := db.ExecContext(ctx, fixture); err != nil {
		t.Fatalf("seed tag fixtures: %v", err)
	}
	return ctx, db
}

func TestTagStoragePersonalIdentityPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	storage := postgres.NewChatStorage(db)
	owner := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, Role: domain.RoleOwner})
	const personal = "Личный чат"
	for _, tag := range []domain.Tag{
		{CompanyID: 1, Name: personal, Slug: "vip"},
		{CompanyID: 1, Name: "VIP", Slug: domain.PersonalChatTagSlug},
	} {
		if _, err := storage.CreateTag(owner, tag); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("create mismatched tag %+v: %v", tag, err)
		}
	}
	for _, tc := range []struct{ name, slug, rename string }{
		{"VIP", "vip", "ЛИЧНЫЙ   чат"},
		{personal, domain.PersonalChatTagSlug, "VIP"},
	} {
		tag, err := storage.CreateTag(owner, domain.Tag{CompanyID: 1, Name: tc.name, Slug: tc.slug})
		if err != nil {
			t.Fatal(err)
		}
		if err := storage.AttachTag(owner, 1, 301, tag.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := storage.UpdateTag(owner, 1, tag.ID, domain.TagPatch{Name: &tc.rename}); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("rename %q to %q: %v", tc.name, tc.rename, err)
		}
		color := domain.TagColorOrange
		updated, err := storage.UpdateTag(owner, 1, tag.ID, domain.TagPatch{Color: &color})
		if err != nil || updated.Name != tc.name || updated.Slug != tc.slug || updated.Color != color {
			t.Fatalf("recolor after rejected rename: %+v, %v", updated, err)
		}
	}
	foreign, err := storage.CreateTag(ctx, domain.Tag{CompanyID: 2, Name: "Foreign", Slug: "foreign"})
	if err != nil {
		t.Fatal(err)
	}
	name := personal
	if _, err := storage.UpdateTag(owner, 1, foreign.ID, domain.TagPatch{Name: &name}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign tag must stay invisible: %v", err)
	}
}

func TestTagStorageManualLifecyclePostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	storage := postgres.NewChatStorage(db)
	owner := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, Role: domain.RoleOwner})
	managerID := int64(1)
	manager := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, Role: domain.RoleManager, EmployeeID: &managerID})
	foreignOwner := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 2, Role: domain.RoleOwner})
	ensure := func(err, expected error) {
		t.Helper()
		if !errors.Is(err, expected) {
			t.Fatalf("received %v, expected %v", err, expected)
		}
	}
	create := func(claims context.Context, company int64, name, slug string) *domain.Tag {
		t.Helper()
		tag, err := storage.CreateTag(claims, domain.Tag{CompanyID: company, Name: name, Slug: slug})
		if err != nil || tag == nil || tag.ID == 0 || tag.CreatedAt.IsZero() {
			t.Fatalf("create tag: %+v, %v", tag, err)
		}
		return tag
	}
	first := create(owner, 1, "Важный", "важный")
	second := create(owner, 1, "Ждём договор", "договор")
	foreign := create(foreignOwner, 2, "Важный", "важный")
	if first.Color != domain.TagColorSlate {
		t.Fatalf("default color = %q", first.Color)
	}
	_, err := storage.CreateTag(owner, *first)
	ensure(err, domain.ErrConflict)
	_, err = storage.CreateTag(manager, *first)
	ensure(err, domain.ErrForbidden)
	_, err = storage.UpdateTag(manager, 1, first.ID, domain.TagPatch{})
	ensure(err, domain.ErrForbidden)
	ensure(storage.DeleteTag(manager, 1, first.ID), domain.ErrForbidden)
	ensure(storage.DeleteTag(owner, 1, foreign.ID), domain.ErrNotFound)

	renamed := "Очень важный"
	color := domain.TagColorOrange
	updated, err := storage.UpdateTag(owner, 1, first.ID, domain.TagPatch{Name: &renamed, Color: &color})
	if err != nil || updated == nil || updated.Name != renamed || updated.Color != color || updated.Slug != first.Slug {
		t.Fatalf("update tag: %+v, %v", updated, err)
	}
	catalog, err := storage.ListTags(manager, 1)
	if err != nil || len(catalog) != 2 {
		t.Fatalf("manager catalog: %+v, %v", catalog, err)
	}
	_, err = storage.ListTags(manager, 2)
	ensure(err, domain.ErrForbidden)
	for _, tag := range catalog {
		if tag.CompanyID != 1 {
			t.Fatalf("foreign tag in catalog: %+v", tag)
		}
	}

	ensure(storage.AttachTag(manager, 1, 302, first.ID), domain.ErrForbidden)
	ensure(storage.DetachTag(manager, 1, 302, first.ID), domain.ErrForbidden)
	_, err = storage.ListChatTags(manager, 1, 302)
	ensure(err, domain.ErrForbidden)
	_, err = storage.ListChatTags(owner, 1, 303)
	ensure(err, domain.ErrNotFound)
	ensure(storage.AttachTag(owner, 1, 303, first.ID), domain.ErrNotFound)
	ensure(storage.AttachTag(manager, 1, 301, foreign.ID), domain.ErrNotFound)
	ensure(storage.DetachTag(manager, 1, 301, foreign.ID), domain.ErrNotFound)

	none, err := storage.ListChatTags(manager, 1, 301)
	if err != nil || none == nil || len(none) != 0 {
		t.Fatalf("empty tags: %+v, %v", none, err)
	}
	ensure(storage.AttachTag(manager, 1, 301, first.ID), nil)
	ensure(storage.AttachTag(manager, 1, 301, first.ID), nil)
	ensure(storage.AttachTag(manager, 1, 301, second.ID), nil)
	ensure(storage.AttachTag(owner, 1, 302, first.ID), nil)
	ensure(storage.AttachTag(foreignOwner, 2, 303, foreign.ID), nil)

	filter := domain.ChatFilter{CompanyID: 1, Tags: []string{first.Slug, second.Slug}, Limit: 1}
	matches, err := storage.ListByFilter(owner, filter)
	if err != nil || len(matches) != 1 || matches[0].ID != 301 || len(matches[0].Tags) != 2 || matches[0].Status != domain.ChatStatusNegotiation {
		t.Fatalf("intersect filter before pagination: %+v, %v", matches, err)
	}
	filter.ExcludeTags = []string{second.Slug}
	matches, err = storage.ListByFilter(owner, filter)
	if err != nil || matches == nil || len(matches) != 0 {
		t.Fatalf("exclude filter: %+v, %v", matches, err)
	}
	filter.Tags = []string{first.Slug}
	filter.ExcludeTags = nil
	matches, err = storage.ListByFilter(manager, filter)
	if err != nil || len(matches) != 1 || matches[0].ID != 301 {
		t.Fatalf("manager scope before pagination: %+v, %v", matches, err)
	}
	filter.Tags = []string{"неизвестный"}
	matches, err = storage.ListByFilter(owner, filter)
	if err != nil || matches == nil || len(matches) != 0 {
		t.Fatalf("unknown included tag: %+v, %v", matches, err)
	}
	ensure(storage.DetachTag(manager, 1, 301, second.ID), nil)
	ensure(storage.DetachTag(manager, 1, 301, second.ID), nil)
	ensure(storage.DeleteTag(owner, 1, first.ID), nil)
	for _, chatID := range []int64{301, 302} {
		tags, err := storage.ListChatTags(owner, 1, chatID)
		if err != nil || tags == nil || len(tags) != 0 {
			t.Errorf("cascade after deletion for chat %d: %+v, %v", chatID, tags, err)
		}
	}
	tags, err := storage.ListChatTags(foreignOwner, 2, 303)
	if err != nil || len(tags) != 1 || tags[0].ID != foreign.ID {
		t.Fatalf("foreign tag changed by cascade: %+v, %v", tags, err)
	}
}

func TestTagStorageConcurrentLimitsPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	storage := postgres.NewChatStorage(db)
	companies := postgres.NewCompanyStorage(db)
	limit := 1
	company, err := companies.Update(ctx, 1, domain.CompanyPatch{MaxTagsPerCompany: &limit, MaxTagsPerChat: &limit})
	if err != nil || company == nil || company.MaxTagsPerCompany != 1 || company.MaxTagsPerChat != 1 {
		t.Fatalf("set both limits: %+v, %v", company, err)
	}
	results := make(chan error, 2)
	assertLimit := func() {
		t.Helper()
		first, second := <-results, <-results
		if second == nil {
			first, second = second, first
		}
		if first != nil || !errors.Is(second, domain.ErrValidation) {
			t.Fatalf("expected one success and one limit error, got %v and %v", first, second)
		}
	}
	for _, slug := range []string{"first", "second"} {
		go func() {
			_, err := storage.CreateTag(ctx, domain.Tag{CompanyID: 1, Name: slug, Slug: slug})
			results <- err
		}()
	}
	assertLimit()
	tags, err := storage.ListTags(ctx, 1)
	if err != nil || len(tags) != 1 {
		t.Fatalf("company limit: %+v, %v", tags, err)
	}
	companyLimit := 2
	if _, err := companies.Update(ctx, 1, domain.CompanyPatch{MaxTagsPerCompany: &companyLimit}); err != nil {
		t.Fatal(err)
	}
	other, err := storage.CreateTag(ctx, domain.Tag{CompanyID: 1, Name: "Third", Slug: "third"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{tags[0].ID, other.ID} {
		go func() { results <- storage.AttachTag(ctx, 1, 301, id) }()
	}
	assertLimit()
	applied, err := storage.ListChatTags(ctx, 1, 301)
	if err != nil || len(applied) != 1 {
		t.Fatalf("chat limit: %+v, %v", applied, err)
	}
	if err := storage.AttachTag(ctx, 1, 301, applied[0].ID); err != nil {
		t.Fatalf("reattach at limit: %v", err)
	}
}

func TestTagMigrationDownUpPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	applyPersonalChatMigration(t, ctx, db, "down")
	applyTagMigration(t, ctx, db, "down")
	var remaining int
	if err := db.GetContext(ctx, &remaining, `
		SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = current_schema()
		AND (table_name IN ('tags', 'chat_tags')
		     OR (table_name = 'companies' AND column_name IN ('max_tags_per_company', 'max_tags_per_chat')))
	`); err != nil || remaining != 0 {
		t.Fatalf("tag artifacts after down: %d, %v", remaining, err)
	}
	applyTagMigration(t, ctx, db, "up")
	company, err := postgres.NewCompanyStorage(db).GetByID(ctx, 1)
	if err != nil || company == nil || company.MaxTagsPerCompany != domain.DefaultMaxTagsPerCompany ||
		company.MaxTagsPerChat != domain.DefaultMaxTagsPerChat {
		t.Fatalf("limits after up: %+v, %v", company, err)
	}
}
