package postgres_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
	"github.com/kraconst/GO_server/internal/usecase"
)

func TestSearchPersonalChatLifecyclePostgres(t *testing.T) {
	f := newSearchTestDB(t)
	chats := postgres.NewChatStorage(f.db)
	alerts := postgres.NewAlertStorage(f.db)
	if _, err := f.db.ExecContext(f.ctx, `
		INSERT INTO tags (id, company_id, name, slug) VALUES (701, 101, 'Личный чат', 'личный-чат');
		INSERT INTO chat_tags (chat_id, tag_id, source, state) VALUES (501, 701, 'auto', 'suggested');
	`); err != nil {
		t.Fatal(err)
	}
	query := domain.MessageSearchQuery{Query: "contract", Limit: 1}
	items, err := f.repo.SearchMessagesFallback(f.owner, searchCompanyA, query)
	assertSearchIDs(t, "suggestion does not hide chat", items, err, f.a2)
	if n, err := f.repo.EnqueueCompanyMessages(f.owner, searchCompanyA); err != nil || n != 4 {
		t.Fatalf("queue before confirmation = %d, %v", n, err)
	}
	if err := chats.AttachTag(f.owner, searchCompanyA, searchChatA, 701); err != nil {
		t.Fatal(err)
	}
	checkExcluded := func(ctx context.Context, company int64, want ...int64) {
		t.Helper()
		ids, err := f.repo.ListPersonalChatIDs(ctx, company)
		if err != nil || ids == nil || !slices.Equal(ids, want) {
			t.Fatalf("excluded chats = %v, %v, want %v", ids, err, want)
		}
	}
	checkExcluded(f.owner, searchCompanyA, searchChatA)
	checkExcluded(f.anna, searchCompanyA, searchChatA)
	checkExcluded(f.boris, searchCompanyA)
	checkExcluded(f.otherOwner, searchCompanyB)
	items, err = f.repo.SearchMessagesFallback(f.owner, searchCompanyA, query)
	assertSearchIDs(t, "excluded before limit", items, err, f.b1)
	items, err = f.repo.SearchMessagesFallback(f.anna, searchCompanyA, query)
	assertSearchIDs(t, "manager fallback", items, err)
	items, err = f.repo.LoadMessagesForSearch(f.owner, searchCompanyA, []int64{f.a2, f.b1, f.c1})
	assertSearchIDs(t, "stale index and foreign hits", items, err, f.b1)

	// New messages still sync into local history, but generate no indexing event.
	sync := postgres.NewTelegramSyncStorage(f.db)
	sync.EnableSearchOutbox()
	result, err := sync.ImportDialog(f.ctx, searchCompanyA, searchAccountA,
		usecase.TelegramDialog{TelegramUserID: 9001, Name: searchContactA},
		[]domain.Message{{TelegramMessageID: 4, Direction: domain.MessageDirectionIn,
			Text: "W3-PRIVATE-NEW", SentAt: f.a2Sent.Add(48 * time.Hour)}})
	if err != nil || result.ChatID != searchChatA || result.NewMessages != 1 {
		t.Fatalf("import = %+v, %v", result, err)
	}
	history, err := postgres.NewMessageStorage(f.db).ListByChat(f.anna, searchCompanyA, searchChatA, 10, 0)
	if err != nil || len(history) != 4 || history[3].Text != "W3-PRIVATE-NEW" {
		t.Fatalf("ordinary history length = %d, %v", len(history), err)
	}
	events, err := f.repo.ClaimOutboxBatch(f.ctx, 10, time.Minute)
	if err != nil || len(events) != 4 {
		t.Fatalf("expected only the original events, got %v, %v", events, err)
	}
	var ids []int64
	for _, ev := range events {
		ids = append(ids, ev.MessageID)
	}
	docs, err := f.repo.LoadSearchDocuments(f.ctx, ids)
	if err != nil || len(docs) != 1 || docs[0].MessageID != f.b1 {
		t.Fatalf("only the working document should reach embeddings, got %d, %v", len(docs), err)
	}
	if n, err := f.repo.EnqueueCompanyMessages(f.owner, searchCompanyA); err != nil || n != 1 {
		t.Fatalf("reindex = %d, %v", n, err)
	}

	filter := domain.ChatFilter{CompanyID: searchCompanyA}
	if all, err := chats.ListByFilter(f.owner, filter); err != nil || len(all) != 2 {
		t.Fatalf("ordinary chat count = %d, %v", len(all), err)
	}
	filter.Query, filter.Limit = "contract", 1
	if got, err := chats.ListByFilter(f.owner, filter); err != nil || len(got) != 1 || got[0].ID != searchChatB {
		t.Fatalf("chat search = %v, %v", got, err)
	}
	archive := domain.AlertFilter{Resolved: domain.AlertResolvedAll}
	if got, err := alerts.ListByCompany(f.owner, searchCompanyA, archive); err != nil || len(got) != 1 || got[0].Type != domain.AlertTypePersonalChat {
		t.Fatalf("owner service alert = %v, %v", got, err)
	}
	filter.Query = ""
	for _, source := range []domain.AccessSource{domain.AccessSourceAssistant, domain.AccessSourceMCP} {
		ctx := domain.WithAccessSource(f.owner, source)
		if got, err := chats.ListByFilter(ctx, filter); err != nil || len(got) != 1 || got[0].ID != searchChatB {
			t.Fatalf("%s unfiltered tool search = %v, %v", source, got, err)
		}
		if got, err := alerts.ListByCompany(ctx, searchCompanyA, archive); err != nil || len(got) != 0 {
			t.Fatalf("%s service alert visible = %v, %v", source, got, err)
		}
	}
	if err := chats.DetachTag(f.owner, searchCompanyA, searchChatA, 701); err != nil {
		t.Fatal(err)
	}
	checkExcluded(f.owner, searchCompanyA)
	items, err = f.repo.SearchMessagesFallback(f.anna, searchCompanyA, query)
	assertSearchIDs(t, "working again", items, err, f.a2)
	if n, err := f.repo.EnqueueCompanyMessages(f.owner, searchCompanyA); err != nil || n != 5 {
		t.Fatalf("reindex after correction = %d, %v", n, err)
	}
	// The original worker skipped personal messages and failed the working
	// one. Its late acknowledgements must not touch the owner's new request.
	for _, ev := range events {
		if ev.MessageID == f.b1 {
			err = f.repo.FailOutbox(f.ctx, []int64{ev.ID}, "stale failure")
		} else {
			err = f.repo.CompleteOutbox(f.ctx, []int64{ev.ID})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	fresh, err := f.repo.ClaimOutboxBatch(f.ctx, 10, time.Minute)
	if err != nil || len(fresh) != 5 {
		t.Fatalf("reindex lost or delayed messages after late acknowledgement: %+v, %v", fresh, err)
	}
	for _, ev := range fresh {
		if ev.Attempts != 0 {
			t.Fatalf("new event inherited an old failure: %+v", ev)
		}
	}
}
