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

func applyPersonalChatMigration(t *testing.T, ctx context.Context, db *sqlx.DB, direction string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", "000023_confirmed_personal_chats."+direction+".sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(raw)); err != nil {
		t.Fatalf("apply personal chat migration %s: %v", direction, err)
	}
}

func TestConfirmedPersonalChatLifecyclePostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	applySuggestedTagMigration(t, ctx, db, "up")
	for _, name := range []string{"000006_create_chat_summaries_and_fks.up.sql", "000014_chat_summary_manual_fields.up.sql"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(raw)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO messages (id, chat_id, telegram_message_id, direction, sent_at, text) VALUES
			(551, 301, 101, 'in', NOW() - INTERVAL '4 hours', 'Synthetic first'),
			(552, 301, 102, 'in', NOW() - INTERVAL '3 hours', 'Synthetic second');
		UPDATE chats SET awaiting_reply_since = NOW() - INTERVAL '4 hours' WHERE id = 301;
		UPDATE chats SET awaiting_reply_since = NOW() - INTERVAL '1 hour' WHERE id = 302;
	`); err != nil {
		t.Fatal(err)
	}

	owner := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, Role: domain.RoleOwner})
	foreign := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 2, Role: domain.RoleOwner})
	employee := int64(1)
	manager := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, Role: domain.RoleManager, EmployeeID: &employee})
	chats := postgres.NewChatStorage(db)
	alerts := postgres.NewAlertStorage(db)
	summaries := postgres.NewChatSummaryStorage(db)
	messages := postgres.NewMessageStorage(db)
	assertError := func(err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("got error %v, want %v", err, want)
		}
	}
	assertPersonal := func(want bool) {
		t.Helper()
		if actual, err := chats.IsConfirmedPersonalChat(manager, 1, 301); err != nil || actual != want {
			t.Fatalf("personal classification: %v, %v; want %v", actual, err, want)
		}
	}
	assertOwnerActive := func(want int) []domain.Alert {
		t.Helper()
		active, err := alerts.ListActiveByCompany(owner, 1)
		if err != nil || len(active) != want {
			t.Fatalf("owner active alerts: %+v, %v; want %d", active, err, want)
		}
		return active
	}

	personal, err := chats.CreateTag(owner, domain.Tag{CompanyID: 1, Name: "Личный чат", Slug: domain.PersonalChatTagSlug})
	if err != nil {
		t.Fatal(err)
	}
	assertError(chats.ApplyAutoTags(manager, 1, 301, 552, []domain.Tag{*personal}), nil)
	assertPersonal(false)
	_, err = chats.IsConfirmedPersonalChat(manager, 1, 302)
	assertError(err, domain.ErrForbidden)
	_, err = chats.IsConfirmedPersonalChat(foreign, 2, 301)
	assertError(err, domain.ErrNotFound)

	assertError(summaries.Upsert(manager, 1, domain.ChatSummary{ChatID: 301, Topic: "Stored work summary", LastMessageID: 551}), nil)
	builtinID, err := alerts.Create(manager, domain.Alert{CompanyID: 1, ChatID: 301, Type: domain.AlertTypeComplaint})
	if err != nil || builtinID == 0 {
		t.Fatalf("initial working alert: %d, %v", builtinID, err)
	}
	assertError(chats.AttachTag(manager, 1, 301, personal.ID), nil)
	assertError(chats.AttachTag(manager, 1, 301, personal.ID), nil)
	assertPersonal(true)
	if count, err := chats.CountConfirmedPersonalMessages(manager, 1, 301); err != nil || count != 2 {
		t.Fatalf("personal history count: %d, %v", count, err)
	}
	_, err = chats.CountConfirmedPersonalMessages(foreign, 2, 301)
	assertError(err, domain.ErrNotFound)
	if history, err := messages.ListByChat(manager, 1, 301, 10, 0); err != nil || len(history) != 2 {
		t.Fatalf("personal history must stay accessible: %+v, %v", history, err)
	}
	personalAlert := assertOwnerActive(1)[0]
	if personalAlert.Type != domain.AlertTypePersonalChat {
		t.Fatalf("unexpected owner alert: %+v", personalAlert)
	}
	if got, err := alerts.ListByCompany(manager, 1, domain.AlertFilter{Resolved: domain.AlertResolvedAll}); err != nil || len(got) != 0 {
		t.Fatalf("manager sees alerts for confirmed personal chat: %+v, %v", got, err)
	}
	assertError(alerts.Resolve(manager, 1, personalAlert.ID), domain.ErrNotFound)
	assertError(alerts.Resolve(owner, 1, personalAlert.ID), nil)
	assertError(chats.AttachTag(manager, 1, 301, personal.ID), nil)
	assertOwnerActive(0)

	if id, err := alerts.Create(manager, domain.Alert{CompanyID: 1, ChatID: 301, Type: domain.AlertTypeUrgent}); err != nil || id != 0 {
		t.Fatalf("working alert entered personal chat: %d, %v", id, err)
	}
	if candidates, err := alerts.FindExpiredNoReplyChats(ctx); err != nil || len(candidates) != 0 {
		t.Fatalf("personal chat entered no_reply candidates: %+v, %v", candidates, err)
	}
	if id, err := alerts.CreateExpiredNoReply(ctx, 1, 301, personalAlert.CreatedAt); err != nil || id != 0 {
		t.Fatalf("stale no_reply candidate entered personal chat: %d, %v", id, err)
	}
	rule, err := alerts.CreateAlertRule(owner, domain.AlertRule{CompanyID: 1, Name: "Rule", Condition: "Synthetic rule condition", IsActive: true})
	if err != nil {
		t.Fatal(err)
	}
	if id, err := alerts.CreateCustomAlert(manager, 1, 301, domain.CustomAlertMatch{RuleID: rule.ID, RuleRevision: rule.Revision, MessageID: 552}); err != nil || id != 0 {
		t.Fatalf("custom alert entered personal chat: %d, %v", id, err)
	}
	assertError(alerts.CloseClientReplyWait(manager, 1, 301, 552), nil)
	assertError(chats.UpdateAutoStatus(manager, 1, 301, domain.ChatStatusLost), nil)
	if chat, err := chats.GetByID(manager, 301); err != nil || chat.Status != domain.ChatStatusNegotiation || chat.AwaitingReplySince == nil {
		t.Fatalf("AI changed personal chat: %+v, %v", chat, err)
	}
	if chats, err := chats.ListByFilter(manager, domain.ChatFilter{CompanyID: 1, UnansweredOnly: true}); err != nil || len(chats) != 0 {
		t.Fatalf("personal chat entered unanswered filter: %+v, %v", chats, err)
	}
	if ordered, err := chats.ListByFilter(owner, domain.ChatFilter{CompanyID: 1, SortBy: domain.ChatSortAwaitingReply}); err != nil || len(ordered) != 2 || ordered[0].ID != 302 || ordered[1].ID != 301 {
		t.Fatalf("personal chat was sorted as a work chat awaiting reply: %+v, %v", ordered, err)
	}
	_, err = summaries.GetByChatID(manager, 1, 301)
	assertError(err, domain.ErrNotFound)
	assertError(summaries.Upsert(manager, 1, domain.ChatSummary{ChatID: 301, Topic: "Late generated summary", LastMessageID: 552}), domain.ErrForbidden)

	assertError(chats.DetachTag(manager, 1, 301, personal.ID), nil)
	assertPersonal(false)
	if count, err := chats.CountConfirmedPersonalMessages(manager, 1, 301); err != nil || count != 2 {
		t.Fatalf("count after concurrent correction: %d, %v", count, err)
	}
	assertError(chats.ApplyAutoTags(manager, 1, 301, 552, []domain.Tag{*personal}), nil)
	if tags, err := chats.ListChatTags(manager, 1, 301); err != nil || len(tags) != 0 {
		t.Fatalf("corrected personal tag was offered again: %+v, %v", tags, err)
	}
	if summary, err := summaries.GetByChatID(manager, 1, 301); err != nil || summary.Topic != "Stored work summary" {
		t.Fatalf("previous work summary was lost or overwritten: %+v, %v", summary, err)
	}
	if archive, err := alerts.ListByCompany(manager, 1, domain.AlertFilter{Resolved: domain.AlertResolvedTrue}); err != nil || len(archive) != 1 || archive[0].ID != builtinID {
		t.Fatalf("working archive not restored after correction: %+v, %v", archive, err)
	}
	assertError(chats.AttachTag(manager, 1, 301, personal.ID), nil)
	assertError(chats.AttachTag(owner, 1, 302, personal.ID), nil)
	assertOwnerActive(2)
	assertError(chats.DeleteTag(owner, 1, personal.ID), domain.ErrConflict)
	assertPersonal(true)
	assertOwnerActive(2)
	_, err = summaries.GetByChatID(owner, 1, 301)
	assertError(err, domain.ErrNotFound)

	// A confirmation in another company must not block an unused tag.
	other, err := chats.CreateTag(foreign, domain.Tag{CompanyID: 2, Name: "Личный чат", Slug: domain.PersonalChatTagSlug})
	assertError(err, nil)
	assertError(chats.DeleteTag(foreign, 2, other.ID), nil)

	assertError(chats.DetachTag(owner, 1, 301, personal.ID), nil)
	assertError(chats.DeleteTag(owner, 1, personal.ID), domain.ErrConflict)
	assertOwnerActive(1)
	assertError(chats.DetachTag(owner, 1, 302, personal.ID), nil)
	assertError(chats.DeleteTag(owner, 1, personal.ID), nil)
	assertPersonal(false)
	assertOwnerActive(0)
}

func TestConfirmedPersonalChatMigrationBackfillsLegacyAssignmentsPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	applySuggestedTagMigration(t, ctx, db, "up")
	applyPersonalChatMigration(t, ctx, db, "down")
	if _, err := db.ExecContext(ctx, `
		INSERT INTO tags (id, company_id, name, slug) VALUES (55, 1, 'Personal', 'личный-чат');
		INSERT INTO chat_tags (chat_id, tag_id, source, state)
		VALUES (301, 55, 'manual', 'active'), (302, 55, 'auto', 'suggested');
		INSERT INTO alerts (company_id, chat_id, type)
		VALUES (1, 301, 'complaint'), (1, 302, 'complaint');
	`); err != nil {
		t.Fatal(err)
	}
	applyPersonalChatMigration(t, ctx, db, "up")
	applyPersonalChatMigration(t, ctx, db, "up")

	var got struct {
		Personal     int `db:"personal"`
		ConfirmedOld int `db:"confirmed_old"`
		SuggestedOld int `db:"suggested_old"`
	}
	if err := db.GetContext(ctx, &got, `
		SELECT COUNT(*) FILTER (WHERE chat_id = 301 AND type = 'personal_chat' AND resolved_at IS NULL) AS personal,
		       COUNT(*) FILTER (WHERE chat_id = 301 AND type = 'complaint' AND resolved_at IS NOT NULL) AS confirmed_old,
		       COUNT(*) FILTER (WHERE chat_id = 302 AND type = 'complaint' AND resolved_at IS NULL) AS suggested_old
		FROM alerts WHERE company_id = 1
	`); err != nil {
		t.Fatal(err)
	}
	if got.Personal != 1 || got.ConfirmedOld != 1 || got.SuggestedOld != 1 {
		t.Fatalf("personal migration archived or generated the wrong alerts: %+v", got)
	}
}
