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

func applySuggestedTagMigration(t *testing.T, ctx context.Context, db *sqlx.DB, direction string) {
	t.Helper()
	path := filepath.Join("..", "..", "..", "migrations", "000022_suggested_chat_tags."+direction+".sql")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(raw)); err != nil {
		t.Fatalf("apply suggested tag migration %s: %v", direction, err)
	}
}

func TestAutoTagLifecyclePostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	applySuggestedTagMigration(t, ctx, db, "up")
	storage := postgres.NewChatStorage(db)
	owner := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, Role: domain.RoleOwner})
	employeeID := int64(1)
	manager := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, Role: domain.RoleManager, EmployeeID: &employeeID})
	create := func(companyID int64, slug string) domain.Tag {
		t.Helper()
		tag, err := storage.CreateTag(ctx, domain.Tag{CompanyID: companyID, Name: slug, Slug: slug})
		if err != nil {
			t.Fatal(err)
		}
		return *tag
	}
	manual := create(1, "manual")
	standard := create(1, "standard")
	more := create(1, "more")
	personal := create(1, domain.PersonalChatTagSlug)
	renamed := create(1, "renamed")
	foreign := create(2, "foreign")
	limit := 2
	if _, err := postgres.NewCompanyStorage(db).Update(ctx, 1, domain.CompanyPatch{MaxTagsPerChat: &limit}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO messages (id, chat_id, telegram_message_id, direction, sent_at) VALUES
			(511, 301, 100, 'in', '2026-12-01T12:00:00Z'),
			(509, 301, 101, 'in', '2026-12-01T12:00:00Z')
	`); err != nil {
		t.Fatal(err)
	}
	if err := storage.AttachTag(manager, 1, 301, manual.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		claims context.Context
		chatID int64
		want   error
	}{
		{manager, 302, domain.ErrForbidden},
		{owner, 303, domain.ErrNotFound},
	} {
		if _, err := storage.ListAutoTagCandidates(tc.claims, 1, tc.chatID); !errors.Is(err, tc.want) {
			t.Fatalf("candidate read for chat %d got %v, want %v", tc.chatID, err, tc.want)
		}
		if err := storage.ApplyAutoTags(tc.claims, 1, tc.chatID, 509, []domain.Tag{standard}); !errors.Is(err, tc.want) {
			t.Fatalf("automatic write for chat %d got %v, want %v", tc.chatID, err, tc.want)
		}
	}
	candidates, err := storage.ListAutoTagCandidates(manager, 1, 301)
	if err != nil || len(candidates) != 4 || candidates[0].ID != standard.ID || candidates[3].ID != renamed.ID {
		t.Fatalf("unassigned company catalogue in ID order: %+v, %v", candidates, err)
	}
	if err := storage.ApplyAutoTags(manager, 1, 301, 511, candidates); err != nil {
		t.Fatal(err)
	}
	if tags, err := storage.ListChatTags(manager, 1, 301); err != nil || len(tags) != 1 || tags[0].ID != manual.ID {
		t.Fatalf("older Telegram message applied an automatic tag: %+v, %v", tags, err)
	}
	changedName := "Updated after analysis"
	if _, err := storage.UpdateTag(owner, 1, renamed.ID, domain.TagPatch{Name: &changedName}); err != nil {
		t.Fatal(err)
	}
	foreign.CompanyID = 1
	if err := storage.ApplyAutoTags(manager, 1, 301, 509, []domain.Tag{foreign, renamed, manual, standard, more, personal}); err != nil {
		t.Fatal(err)
	}
	tags, err := storage.ListChatTags(manager, 1, 301)
	if err != nil || len(tags) != 3 {
		t.Fatalf("visible chat tags: %+v, %v", tags, err)
	}
	byID := make(map[int64]domain.Tag, len(tags))
	for _, tag := range tags {
		byID[tag.ID] = tag
	}
	if byID[manual.ID].Source != domain.TagSourceManual || byID[manual.ID].State != domain.TagStateActive ||
		byID[standard.ID].Source != domain.TagSourceAuto || byID[standard.ID].State != domain.TagStateActive ||
		byID[personal.ID].Source != domain.TagSourceAuto || byID[personal.ID].State != domain.TagStateSuggested {
		t.Fatalf("manual/automatic states not preserved: %+v", byID)
	}
	for _, filter := range []domain.ChatFilter{
		{CompanyID: 1, Tags: []string{personal.Slug}},
		{CompanyID: 1, ExcludeTags: []string{personal.Slug}, Tags: []string{standard.Slug}},
	} {
		chats, err := storage.ListByFilter(manager, filter)
		if err != nil {
			t.Fatal(err)
		}
		if filter.ExcludeTags == nil {
			if len(chats) != 0 {
				t.Fatalf("a suggestion matched the active tag filter: %+v", chats)
			}
		} else if len(chats) != 1 || chats[0].ID != 301 || len(chats[0].Tags) != 3 {
			t.Fatalf("a suggestion hid the chat or was absent from display data: %+v", chats)
		}
	}
	for _, tag := range []domain.Tag{personal, standard} {
		if err := storage.DetachTag(manager, 1, 301, tag.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := storage.ApplyAutoTags(manager, 1, 301, 509, []domain.Tag{personal, standard}); err != nil {
		t.Fatal(err)
	}
	if tags, err := storage.ListChatTags(manager, 1, 301); err != nil || len(tags) != 1 || tags[0].ID != manual.ID {
		t.Fatalf("rejected automatic tags reappeared: %+v, %v", tags, err)
	}
	if candidates, err := storage.ListAutoTagCandidates(manager, 1, 301); err != nil || len(candidates) != 2 || candidates[0].ID != more.ID {
		t.Fatalf("suppressed tags reached the candidate list: %+v, %v", candidates, err)
	}
}

func TestSuggestedTagMigrationDownUpPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	applySuggestedTagMigration(t, ctx, db, "up")
	if _, err := db.ExecContext(ctx, `
		INSERT INTO tags (id, company_id, name, slug) VALUES (51, 1, 'One', 'one'), (52, 1, 'Two', 'two'), (53, 1, 'Three', 'three');
		INSERT INTO chat_tags (chat_id, tag_id, source, state)
		VALUES (301, 51, 'manual', 'active'), (301, 52, 'auto', 'muted'), (301, 53, 'auto', 'suggested');
	`); err != nil {
		t.Fatal(err)
	}
	applySuggestedTagMigration(t, ctx, db, "down")
	var states []string
	if err := db.SelectContext(ctx, &states, `SELECT state FROM chat_tags WHERE chat_id = 301 ORDER BY tag_id`); err != nil ||
		len(states) != 2 || states[0] != "active" || states[1] != "muted" {
		t.Fatalf("down lost preserved assignments or kept a suggestion: %v, %v", states, err)
	}
	applySuggestedTagMigration(t, ctx, db, "up")
	if _, err := db.ExecContext(ctx, `INSERT INTO chat_tags (chat_id, tag_id, source, state) VALUES (301, 53, 'manual', 'suggested')`); err == nil {
		t.Fatal("up allowed a manual suggestion")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO chat_tags (chat_id, tag_id, source, state) VALUES (301, 53, 'auto', 'suggested')`); err != nil {
		t.Fatal(err)
	}
}
