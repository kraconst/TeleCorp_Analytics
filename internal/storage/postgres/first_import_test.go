package postgres_test

import (
	"errors"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
	"github.com/kraconst/GO_server/internal/usecase"
)

func TestFirstImportStorageEnqueuesOneJobForAssignedFirstConnection(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	accounts := postgres.NewAccountStorage(db)
	imports := postgres.NewTelegramSyncStorage(db)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO account_assignments (account_id, employee_id) VALUES (13, 1), (14, 1);
		UPDATE accounts SET telegram_user_id = 1400 WHERE id = 14;
	`); err != nil {
		t.Fatal(err)
	}
	connect := func(id, userID int64) {
		t.Helper()
		account, err := accounts.LoadTelegramEnrollment(ctx, 1, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := accounts.ActivateTelegramSession(ctx, account, userID, []byte{1}); err != nil {
			t.Fatal(err)
		}
	}
	connect(13, 1300)
	connect(13, 1300)
	connect(14, 1400)
	connect(11, 1100)
	job, err := imports.GetFirstImport(ctx, 1, 13)
	if err != nil || job.Status != domain.FirstImportQueued || job.NewChats != 0 || job.NewMessages != 0 {
		t.Fatalf("queued first import = %+v, %v", job, err)
	}
	for _, id := range []int64{11, 14} {
		if _, err := imports.GetFirstImport(ctx, 1, id); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("unexpected job for account %d: %v", id, err)
		}
	}
	if _, err := imports.GetFirstImport(ctx, 2, 13); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign job lookup: %v", err)
	}
	jobToRun, err := imports.ClaimFirstImport(ctx, "enrollment", time.Minute)
	if err != nil || jobToRun == nil || jobToRun.AccountID != 13 {
		t.Fatalf("claim first enrollment = %+v, %v", jobToRun, err)
	}
	if err := imports.FinishFirstImport(ctx, 1, 13, "enrollment", "session_invalid"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.Disconnect(ctx, 1, 13); err != nil {
		t.Fatal(err)
	}
	connect(13, 1300)
	job, err = imports.GetFirstImport(ctx, 1, 13)
	if err != nil || job.Status != domain.FirstImportQueued || job.Error != "" {
		t.Fatalf("reconnection did not resume the first import: %+v, %v", job, err)
	}
	eligible, err := imports.ListSyncAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range eligible {
		if ref.AccountID == 13 {
			t.Fatalf("queued first import reached scheduled sync: %v", eligible)
		}
	}
}

func TestFirstImportStorageLeasesAndRetainsCommittedCountsAcrossRetries(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	accounts := postgres.NewAccountStorage(db)
	imports := postgres.NewTelegramSyncStorage(db)
	if _, err := db.ExecContext(ctx, `INSERT INTO account_first_imports (company_id, account_id) VALUES (1, 10), (1, 13)`); err != nil {
		t.Fatal(err)
	}
	job, err := imports.ClaimFirstImport(ctx, "first", time.Minute)
	if err != nil || job == nil || job.AccountID != 10 || job.Status != domain.FirstImportRunning {
		t.Fatalf("claim = %+v, %v", job, err)
	}
	if job, err := imports.ClaimFirstImport(ctx, "other", time.Minute); err != nil || job != nil {
		t.Fatalf("claim should skip leased and inactive jobs: %+v, %v", job, err)
	}
	if result, err := imports.RetryFirstImport(ctx, 1, 10); err != nil || result.Status != domain.FirstImportRunning {
		t.Fatalf("repeat while running = %+v, %v", result, err)
	}
	if err := imports.FinishFirstImport(ctx, 1, 10, "other", ""); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("finish another worker's job: %v", err)
	}
	if err := imports.FinishFirstImport(ctx, 2, 10, "first", ""); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("finish foreign job: %v", err)
	}
	dialog := usecase.TelegramDialog{TelegramUserID: 400, Name: "Contact"}
	items := []domain.Message{{TelegramMessageID: 1, Direction: domain.MessageDirectionIn, SentAt: time.Now().UTC()}}
	if result, err := imports.ImportDialog(ctx, 1, 10, dialog, items); err != nil || !result.NewChat || result.NewMessages != 1 {
		t.Fatalf("first dialog import = %+v, %v", result, err)
	}
	if result, err := imports.ImportDialog(ctx, 1, 10, dialog, items); err != nil || result.NewChat || result.NewMessages != 0 {
		t.Fatalf("repeated dialog import = %+v, %v", result, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE account_first_imports SET lease_until = NOW() - INTERVAL '1 second' WHERE account_id = 10`); err != nil {
		t.Fatal(err)
	}
	if err := imports.FinishFirstImport(ctx, 1, 10, "first", ""); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expired lease completed: %v", err)
	}
	job, err = imports.ClaimFirstImport(ctx, "second", time.Minute)
	if err != nil || job == nil || job.AccountID != 10 || job.NewChats != 1 || job.NewMessages != 1 {
		t.Fatalf("reclaim = %+v, %v", job, err)
	}
	if err := imports.FinishFirstImport(ctx, 1, 10, "second", "sync_failed"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.Disconnect(ctx, 1, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := imports.RetryFirstImport(ctx, 1, 10); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("retry while disconnected: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE accounts SET status = 'active', session = decode('01', 'hex') WHERE company_id = 1 AND id = 10`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		result, err := imports.RetryFirstImport(ctx, 1, 10)
		if err != nil || result.Status != domain.FirstImportQueued || result.Error != "" || result.NewChats != 1 || result.NewMessages != 1 {
			t.Fatalf("retry = %+v, %v", result, err)
		}
	}
	if job, err := imports.ClaimFirstImport(ctx, "third", time.Minute); err != nil || job == nil || job.AccountID != 10 {
		t.Fatalf("claim after retry = %+v, %v", job, err)
	}
	if err := imports.FinishFirstImport(ctx, 1, 10, "third", ""); err != nil {
		t.Fatal(err)
	}
	items[0].TelegramMessageID++
	if result, err := imports.ImportDialog(ctx, 1, 10, dialog, items); err != nil || result.NewMessages != 1 {
		t.Fatalf("later import = %+v, %v", result, err)
	}
	result, err := imports.GetFirstImport(ctx, 1, 10)
	if err != nil || result.Status != domain.FirstImportSucceeded || result.NewChats != 1 || result.NewMessages != 1 {
		t.Fatalf("completed first import = %+v, %v", result, err)
	}
}
