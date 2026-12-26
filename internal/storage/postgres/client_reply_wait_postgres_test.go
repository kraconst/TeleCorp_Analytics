package postgres_test

import (
	"errors"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
	"github.com/kraconst/GO_server/internal/usecase"
)

func TestClientReplyWaitStorageClosureAndRenewal(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	applyTagMigration(t, ctx, db, "up")
	syncRepo := postgres.NewTelegramSyncStorage(db)
	messages := postgres.NewMessageStorage(db)
	chats := postgres.NewChatStorage(db)
	alerts := postgres.NewAlertStorage(db)
	stats := postgres.NewAccountDailyStatsStorage(db)

	const companyID, accountID = 1, 10
	dialog := usecase.TelegramDialog{TelegramUserID: 301, Name: "Reply wait fixture"}
	now := time.Now().UTC().Truncate(time.Second)
	acknowledgedAt := now.Add(-3 * time.Hour)
	importMessages := func(items ...domain.Message) int64 {
		t.Helper()
		result, err := syncRepo.ImportDialog(ctx, companyID, accountID, dialog, items)
		if err != nil || result.ChatID == 0 {
			t.Fatalf("import dialog: %+v, %v", result, err)
		}
		return result.ChatID
	}
	chatID := importMessages(
		domain.Message{TelegramMessageID: 20, Direction: domain.MessageDirectionOut, SentAt: acknowledgedAt.Add(-time.Minute)},
		domain.Message{TelegramMessageID: 30, Direction: domain.MessageDirectionIn, SentAt: acknowledgedAt},
	)
	latest, err := messages.ListLatestByChat(ctx, companyID, chatID, 1)
	if err != nil || len(latest) != 1 || latest[0].TelegramMessageID != 30 {
		t.Fatalf("load analyzed message: %+v, %v", latest, err)
	}
	analyzedID := latest[0].ID

	assertWaiting := func(want *time.Time) {
		t.Helper()
		chat, err := chats.GetByID(ctx, chatID)
		if err != nil {
			t.Fatal(err)
		}
		if (want == nil && chat.AwaitingReplySince != nil) ||
			(want != nil && (chat.AwaitingReplySince == nil || !chat.AwaitingReplySince.Equal(*want))) {
			t.Fatalf("awaiting_reply_since = %v, want %v", chat.AwaitingReplySince, want)
		}
	}
	assertOverdue := func(want int) {
		t.Helper()
		filtered, err := chats.ListByFilter(ctx, domain.ChatFilter{CompanyID: companyID, UnansweredOnly: true})
		if err != nil || len(filtered) != want || (want == 1 && filtered[0].ID != chatID) {
			t.Fatalf("unanswered chat filter: %+v, %v, want %d", filtered, err, want)
		}
		dashboard, err := stats.GetDashboard(ctx, companyID, now.AddDate(0, 0, -1), now)
		if err != nil || dashboard == nil || dashboard.UnansweredChats != want {
			t.Fatalf("dashboard unanswered chats: %+v, %v, want %d", dashboard, err, want)
		}
	}
	assertWaiting(&acknowledgedAt)
	assertOverdue(1)

	candidates, err := alerts.FindExpiredNoReplyChats(ctx)
	if err != nil || len(candidates) != 1 || candidates[0].ChatID != chatID {
		t.Fatalf("expired reply candidates: %+v, %v", candidates, err)
	}
	setThreshold := func(value time.Duration) {
		t.Helper()
		if _, err := db.ExecContext(ctx, "UPDATE companies SET no_reply_threshold = $1 WHERE id = $2", int64(value), companyID); err != nil {
			t.Fatal(err)
		}
	}
	setThreshold(4 * time.Hour)
	if id, err := alerts.CreateExpiredNoReply(ctx, candidates[0].CompanyID, candidates[0].ChatID, now); err != nil || id != 0 {
		t.Fatalf("previously selected candidate ignored the new threshold: id=%d, %v", id, err)
	}
	setThreshold(2 * time.Hour)
	alertID, err := alerts.CreateExpiredNoReply(ctx, companyID, chatID, now)
	if err != nil || alertID == 0 {
		t.Fatalf("create expired no_reply: id=%d, %v", alertID, err)
	}
	if id, err := alerts.CreateExpiredNoReply(ctx, companyID, chatID, now); err != nil || id != 0 {
		t.Fatalf("duplicate no_reply was not skipped: id=%d, %v", id, err)
	}
	complaint, err := alerts.Create(ctx, domain.Alert{CompanyID: companyID, ChatID: chatID, Type: domain.AlertTypeComplaint})
	if err != nil || complaint == 0 {
		t.Fatalf("create unrelated alert: id=%d, %v", complaint, err)
	}
	if err := alerts.CloseClientReplyWait(ctx, 2, chatID, analyzedID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("another company could close the wait: %v", err)
	}
	assertWaiting(&acknowledgedAt)

	if err := alerts.CloseClientReplyWait(ctx, companyID, chatID, analyzedID); err != nil {
		t.Fatal(err)
	}
	assertWaiting(nil)
	assertOverdue(0)
	archived, err := alerts.ListByCompany(ctx, companyID, domain.AlertFilter{Resolved: domain.AlertResolvedTrue})
	if err != nil || len(archived) != 1 || archived[0].ID != alertID || archived[0].ResolvedAt == nil {
		t.Fatalf("no_reply archive: %+v, %v", archived, err)
	}
	active, err := alerts.ListActiveByCompany(ctx, companyID)
	if err != nil || len(active) != 1 || active[0].ID != complaint {
		t.Fatalf("unrelated active alert must survive: %+v, %v", active, err)
	}
	if id, err := alerts.CreateExpiredNoReply(ctx, candidates[0].CompanyID, candidates[0].ChatID, now); err != nil || id != 0 {
		t.Fatalf("previously selected candidate recreated closed alert: id=%d, %v", id, err)
	}

	importMessages(domain.Message{TelegramMessageID: 29, Direction: domain.MessageDirectionIn, SentAt: acknowledgedAt})
	assertWaiting(nil)
	assertOverdue(0)

	newRequestAt := acknowledgedAt.Add(time.Minute)
	importMessages(
		domain.Message{TelegramMessageID: 32, Direction: domain.MessageDirectionIn, SentAt: newRequestAt.Add(time.Minute)},
		domain.Message{TelegramMessageID: 31, Direction: domain.MessageDirectionIn, SentAt: newRequestAt},
	)
	if err := alerts.CloseClientReplyWait(ctx, companyID, chatID, analyzedID); err != nil {
		t.Fatal(err)
	}
	assertWaiting(&newRequestAt)
	assertOverdue(1)
	if id, err := alerts.CreateExpiredNoReply(ctx, companyID, chatID, now); err != nil || id == 0 || id == alertID {
		t.Fatalf("new request should have a new no_reply: id=%d, %v", id, err)
	}
}

func TestClientReplyWaitStorageChecksTelegramOrderWithinASecond(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	syncRepo := postgres.NewTelegramSyncStorage(db)
	messages := postgres.NewMessageStorage(db)
	alerts := postgres.NewAlertStorage(db)
	dialog := usecase.TelegramDialog{TelegramUserID: 302, Name: "Same-second fixture"}
	sentAt := time.Now().UTC().Truncate(time.Second)
	result, err := syncRepo.ImportDialog(ctx, 1, 10, dialog, []domain.Message{
		{TelegramMessageID: 42, Direction: domain.MessageDirectionIn, SentAt: sentAt},
		{TelegramMessageID: 41, Direction: domain.MessageDirectionIn, SentAt: sentAt},
	})
	if err != nil {
		t.Fatal(err)
	}
	analyzed, err := messages.ListLatestByChat(ctx, 1, result.ChatID, 1)
	if err != nil || len(analyzed) != 1 || analyzed[0].TelegramMessageID != 42 {
		t.Fatalf("expected the newest Telegram message despite backfill: %+v, %v", analyzed, err)
	}
	var backfillID int64
	if err := db.GetContext(ctx, &backfillID, "SELECT id FROM messages WHERE chat_id = $1 AND telegram_message_id = 41", result.ChatID); err != nil {
		t.Fatal(err)
	}
	if err := alerts.CloseClientReplyWait(ctx, 1, result.ChatID, backfillID); err != nil {
		t.Fatal(err)
	}
	chat, err := postgres.NewChatStorage(db).GetByID(ctx, result.ChatID)
	if err != nil || chat.AwaitingReplySince == nil || !chat.AwaitingReplySince.Equal(sentAt) {
		t.Fatalf("closing a same-second backfill stopped the newer wait: %+v, %v", chat, err)
	}
	if err := alerts.CloseClientReplyWait(ctx, 1, result.ChatID, analyzed[0].ID); err != nil {
		t.Fatal(err)
	}
	chat, err = postgres.NewChatStorage(db).GetByID(ctx, result.ChatID)
	if err != nil || chat.AwaitingReplySince != nil {
		t.Fatalf("closing the newest Telegram message did not stop the wait: %+v, %v", chat, err)
	}
}
