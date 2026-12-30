package postgres_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
	"github.com/kraconst/GO_server/internal/usecase"
)

func migrateSummaryQueue(t *testing.T, ctx context.Context, db *sqlx.DB, direction string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", "000027_summary_jobs."+direction+".sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(raw)); err != nil {
		t.Fatal(err)
	}
}

func TestSummaryQueueBlockedImportRollback(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	migrateSummaryQueue(t, ctx, db, "up")
	repo := postgres.NewTelegramSyncStorage(db)
	repo.EnableSummaryQueue()
	dialog := usecase.TelegramDialog{TelegramUserID: 100, Name: "Contact"}
	msg := domain.Message{TelegramMessageID: 1, Direction: domain.MessageDirectionIn, SentAt: time.Unix(1800000000, 0).UTC()}
	first, err := repo.ImportDialog(ctx, 1, 10, dialog, []domain.Message{msg})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var revision int64
	if err := tx.GetContext(ctx, &revision, `SELECT revision FROM summary_jobs WHERE company_id=1 AND chat_id=$1 FOR UPDATE`, first.ChatID); err != nil {
		t.Fatal(err)
	}
	msg.TelegramMessageID++
	msg.SentAt = msg.SentAt.Add(time.Second)
	guard, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	start := time.Now()
	_, err = repo.ImportDialog(guard, 1, 10, dialog, []domain.Message{msg})
	if !errors.Is(err, context.DeadlineExceeded) || guard.Err() != nil || time.Since(start) > 6*time.Second {
		t.Fatalf("blocked queue after %s: %v", time.Since(start), err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var intact bool
	if err := db.GetContext(ctx, &intact, `
		SELECT revision = $2 AND (SELECT COUNT(*) FROM messages WHERE chat_id=$1)=1
			AND (SELECT SUM(messages_in) FROM account_daily_stats WHERE account_id=10)=1
		FROM summary_jobs WHERE company_id=1 AND chat_id=$1`, first.ChatID, revision); err != nil || !intact {
		t.Fatalf("import leaked through rollback: %v, %v", intact, err)
	}
}

func TestSummaryQueueImportAndMigration(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	syncRepo := postgres.NewTelegramSyncStorage(db)
	q := postgres.NewChatSummaryStorage(db)
	dialog := usecase.TelegramDialog{TelegramUserID: 100, Name: "Contact"}
	batch := func(id int64) []domain.Message {
		return []domain.Message{{TelegramMessageID: id, Direction: domain.MessageDirectionIn, SentAt: time.Unix(1800000000+id, 0).UTC()}}
	}
	importOne := func(id int64) int64 {
		t.Helper()
		result, err := syncRepo.ImportDialog(ctx, 1, 10, dialog, batch(id))
		if err != nil {
			t.Fatal(err)
		}
		return result.ChatID
	}
	depth := func(want int) {
		t.Helper()
		if got, err := q.SummaryQueueDepth(ctx); err != nil || got != want {
			t.Fatalf("depth %d, want %d: %v", got, want, err)
		}
	}
	chatID := importOne(1)
	migrateSummaryQueue(t, ctx, db, "up")
	importOne(2) // AI disabled
	depth(0)
	syncRepo.EnableSummaryQueue()
	importOne(2)
	depth(0)
	importOne(3)
	importOne(3)
	depth(1)
	if err := q.EnqueueSummary(ctx, 2, chatID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign enqueue: %v", err)
	}
	job, err := q.ClaimSummary(ctx, time.Minute)
	if err != nil || job == nil || job.Revision != 1 || job.CompanyID != 1 || job.ChatID != chatID {
		t.Fatalf("claim: %+v %v", job, err)
	}
	depth(0)
	other := *job
	other.CompanyID = 2
	if err := q.FinishSummary(ctx, other, domain.SummaryDone, 0); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("foreign finish: %v", err)
	}
	for _, outcome := range []domain.SummaryOutcome{domain.SummaryDone, domain.SummaryRetry, domain.SummaryFailed, domain.SummaryRelease} {
		importOne(job.Revision + 3)
		if next, err := q.ClaimSummary(ctx, time.Minute); err != nil || next != nil {
			t.Fatalf("early re-claim: %+v %v", next, err)
		}
		if err := q.FinishSummary(ctx, *job, outcome, time.Hour); err != nil {
			t.Fatal(err)
		}
		next, err := q.ClaimSummary(ctx, time.Minute)
		if err != nil || next == nil || next.Revision != job.Revision+1 || next.Attempts != 0 {
			t.Fatalf("after %s: %+v %v", outcome, next, err)
		}
		job = next
	}
	if err := q.FinishSummary(ctx, *job, domain.SummaryDone, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
 WITH personal AS (INSERT INTO tags(company_id,name,slug) VALUES (1,'Personal',$1) RETURNING id)
 INSERT INTO chat_tags(chat_id,tag_id) SELECT $2,id FROM personal`, domain.PersonalChatTagSlug, chatID); err != nil {
		t.Fatal(err)
	}
	importOne(8)
	if err := q.EnqueueSummary(ctx, 1, chatID); err != nil {
		t.Fatal(err)
	}
	depth(0)
	migrateSummaryQueue(t, ctx, db, "down")
	var removed bool
	if err := db.GetContext(ctx, &removed, `SELECT to_regclass('summary_jobs') IS NULL AND to_regclass('summary_job_lease_seq') IS NULL`); err != nil || !removed {
		t.Fatalf("down: %v %v", removed, err)
	}
	dialog.TelegramUserID = 101
	if _, err := syncRepo.ImportDialog(ctx, 1, 10, dialog, batch(9)); err == nil {
		t.Fatal("missing queue did not abort import")
	}
	for user, want := range map[int64]int64{100: 8, 101: 0} {
		if got, err := syncRepo.DialogCheckpoint(ctx, 1, 10, user); err != nil || got != want {
			t.Fatalf("checkpoint %d: %d %v", user, got, err)
		}
	}
	migrateSummaryQueue(t, ctx, db, "up")
	depth(0)
}

func TestSummaryQueueLeaseAndRetry(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	migrateSummaryQueue(t, ctx, db, "up")
	q := postgres.NewChatSummaryStorage(db)
	chat, err := postgres.NewTelegramSyncStorage(db).ImportDialog(ctx, 1, 10, usecase.TelegramDialog{TelegramUserID: 100, Name: "Contact"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	enqueue := func() {
		t.Helper()
		if err := q.EnqueueSummary(ctx, 1, chat.ChatID); err != nil {
			t.Fatal(err)
		}
	}
	claim := func(attempts int) domain.SummaryJob {
		t.Helper()
		j, err := q.ClaimSummary(ctx, time.Minute)
		if err != nil || j == nil || j.Attempts != attempts {
			t.Fatalf("claim want attempts %d: %+v %v", attempts, j, err)
		}
		return *j
	}
	empty := func() {
		t.Helper()
		if j, err := q.ClaimSummary(ctx, time.Minute); err != nil || j != nil {
			t.Fatalf("unexpected claim: %+v %v", j, err)
		}
	}
	enqueue()
	old := claim(0)
	if err := q.RenewSummary(ctx, old, time.Hour); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := q.FinishSummary(cancelled, old, domain.SummaryDone, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	empty()
	if _, err := db.ExecContext(ctx, `UPDATE summary_jobs SET lease_until = NOW()`); err != nil {
		t.Fatal(err)
	}
	if err := q.RenewSummary(ctx, old, time.Hour); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expired renewal: %v", err)
	}
	if err := q.FinishSummary(ctx, old, domain.SummaryDone, 0); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expired finish: %v", err)
	}
	q = postgres.NewChatSummaryStorage(db)
	fresh := claim(0)
	if err := q.FinishSummary(ctx, old, domain.SummaryDone, 0); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("stale finish: %v", err)
	}
	if err := q.FinishSummary(ctx, fresh, domain.SummaryRelease, 0); err != nil {
		t.Fatal(err)
	}
	if err := q.FinishSummary(ctx, claim(0), domain.SummaryRetry, time.Hour); err != nil {
		t.Fatal(err)
	}
	empty()
	if _, err := db.ExecContext(ctx, `UPDATE summary_jobs SET available_at = NOW()`); err != nil {
		t.Fatal(err)
	}
	if err := q.FinishSummary(ctx, claim(1), domain.SummaryFailed, 0); err != nil {
		t.Fatal(err)
	}
	empty()
	enqueue()
	if err := q.FinishSummary(ctx, claim(0), domain.SummaryDone, 0); err != nil {
		t.Fatal(err)
	}
	empty()
}

func TestSummaryQueueConcurrentClaims(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	migrateSummaryQueue(t, ctx, db, "up")
	q := postgres.NewChatSummaryStorage(db)
	if _, err := db.ExecContext(ctx, `
 INSERT INTO contacts(company_id, telegram_user_id, name) SELECT 1, n, 'Contact' FROM generate_series(1,1000) n;
 INSERT INTO chats(account_id, contact_id) SELECT 10, id FROM contacts;
 INSERT INTO summary_jobs(company_id, chat_id) SELECT 1, id FROM chats;
`); err != nil {
		t.Fatal(err)
	}
	if n, err := q.SummaryQueueDepth(ctx); err != nil || n != 1000 {
		t.Fatalf("depth: %d %v", n, err)
	}
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var locked int64
	if err := tx.GetContext(ctx, &locked, `SELECT chat_id FROM summary_jobs ORDER BY chat_id LIMIT 1 FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	type result struct {
		job *domain.SummaryJob
		err error
	}
	const workers = 8
	results := make(chan result, workers)
	for range workers {
		go func() {
			j, err := q.ClaimSummary(ctx, time.Minute)
			results <- result{j, err}
		}()
	}
	seen := map[int64]bool{locked: true}
	for range workers {
		r := <-results
		if r.err != nil || r.job == nil || seen[r.job.ChatID] {
			t.Errorf("duplicate, locked or missing claim: %+v %v", r.job, r.err)
			continue
		}
		seen[r.job.ChatID] = true
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if j, err := q.ClaimSummary(ctx, time.Minute); err != nil || j == nil || j.ChatID != locked {
		t.Fatalf("unlocked claim: %+v %v", j, err)
	}
}
