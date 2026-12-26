package postgres_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func TestChatSummaryReverseImportPostgres(t *testing.T) {
	f := newSearchTestDB(t)
	repo := postgres.NewChatSummaryStorage(f.db)
	sent := f.a2Sent.Add(48 * time.Hour)
	insert := func(telegramID int64) int64 {
		t.Helper()
		var id int64
		if err := f.db.GetContext(f.ctx, &id, `
			INSERT INTO messages (chat_id, telegram_message_id, direction, sent_at)
			VALUES ($1, $2, 'in', $3) RETURNING id
		`, searchChatA, telegramID, sent); err != nil {
			t.Fatal(err)
		}
		return id
	}
	newer, older := insert(102), insert(101)
	if newer >= older {
		t.Fatal("fixture needs reverse import order")
	}
	save := func(s domain.ChatSummary) {
		t.Helper()
		if err := repo.Upsert(f.owner, searchCompanyA, s); err != nil {
			t.Fatal(err)
		}
	}
	// A previous release picked the larger local ID when timestamps matched.
	save(domain.ChatSummary{ChatID: searchChatA, LastMessageID: older, Topic: "Manual", ManualEdit: true, GeneratedAt: sent})
	updated := domain.ChatSummary{
		ChatID: searchChatA, LastMessageID: newer, Topic: "AI", NextStep: "Current", GeneratedAt: sent.Add(time.Minute),
	}
	save(updated)
	stale := updated
	stale.LastMessageID, stale.NextStep = older, "Obsolete"
	stale.GeneratedAt = updated.GeneratedAt.Add(time.Minute)
	save(stale)
	stale.ManualEdit, stale.BaseGeneratedAt = true, &updated.GeneratedAt
	if err := repo.Upsert(f.owner, searchCompanyA, stale); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("stale manual message: %v, want conflict", err)
	}
	got, err := repo.GetByChatID(f.owner, searchCompanyA, searchChatA)
	if err != nil || got.LastMessageID != newer || got.Topic != "Manual" || got.NextStep != updated.NextStep ||
		!got.GeneratedAt.Equal(updated.GeneratedAt) {
		t.Fatalf("unexpected summary after reverse import and late saves: %+v, %v", got, err)
	}
}

func TestChatSummaryManualFieldsPostgres(t *testing.T) {
	ctx, db := newAuthTestDB(t)
	applyMigration := func(name string) {
		t.Helper()
		content, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(content)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	applyMigration("000002_create_messages.up.sql")
	applyMigration("000005_create_alerts.up.sql")
	applyMigration("000006_create_chat_summaries_and_fks.up.sql")
	applyMigration("000016_chat_tags.up.sql")
	applyMigration("000021_custom_alert_rules.up.sql")
	applyMigration("000023_confirmed_personal_chats.up.sql")
	const fixtures = `
		INSERT INTO companies (id, name) VALUES (1, 'Company');
		INSERT INTO employees (id, company_id, name) VALUES (10, 1, 'Owner');
		INSERT INTO accounts (id, company_id, employee_id, phone) VALUES (20, 1, 10, '+1001');
		INSERT INTO contacts (id, company_id, telegram_user_id, name) VALUES (30, 1, 100, 'Contact'), (31, 1, 101, 'Other contact');
		INSERT INTO chats (id, account_id, contact_id) VALUES (40, 20, 30), (41, 20, 31);
		INSERT INTO messages (id, chat_id, telegram_message_id, direction) VALUES
			(11, 40, 101, 'in'), (12, 40, 102, 'in'), (13, 41, 103, 'in');
		INSERT INTO chat_summaries (chat_id, topic, last_message_id) VALUES (40, 'Legacy summary', 10);
	`
	if _, err := db.ExecContext(ctx, fixtures); err != nil {
		t.Fatal(err)
	}
	applyMigration("000014_chat_summary_manual_fields.up.sql")

	summaries := postgres.NewChatSummaryStorage(db)
	save := func(summary domain.ChatSummary) {
		t.Helper()
		if err := summaries.Upsert(ctx, 1, summary); err != nil {
			t.Fatal(err)
		}
	}
	read := func() domain.ChatSummary {
		t.Helper()
		summary, err := summaries.GetByChatID(ctx, 1, 40)
		if err != nil {
			t.Fatal(err)
		}
		return *summary
	}

	initial := domain.ChatSummary{
		ChatID: 40, Topic: "Updated legacy topic", Agreements: "Initial agreement",
		NextStep: "Send invoice", OpenQuestions: "Which delivery slot?", Risk: domain.RiskLow, LastMessageID: 11,
		GeneratedAt: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
	}
	save(initial)
	if got := read(); got.Topic != initial.Topic {
		t.Fatalf("legacy topic stayed locked: %+v", got)
	}

	manual := initial
	manual.Topic = "Owner corrected topic"
	manual.OpenQuestions = ""
	manual.ManualEdit = true
	manual.GeneratedAt = initial.GeneratedAt.Add(time.Second)
	manual.BaseGeneratedAt = &initial.GeneratedAt
	save(manual)

	for _, invalid := range []int64{13, 999999} {
		edit := manual
		edit.LastMessageID, edit.Topic, edit.BaseGeneratedAt = invalid, "Invalid edit", &manual.GeneratedAt
		if err := summaries.Upsert(ctx, 1, edit); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("manual edit with message %d: got %v, want validation", invalid, err)
		}
		if got := read(); got.LastMessageID != 11 || got.Topic != manual.Topic {
			t.Fatalf("invalid edit changed summary: %+v", got)
		}
	}

	generated := initial
	generated.Topic = "AI topic"
	generated.OpenQuestions = "AI question"
	generated.Agreements = "New agreement"
	generated.NextStep = "Send contract"
	generated.Risk = domain.RiskMedium
	generated.GeneratedAt = manual.GeneratedAt.Add(time.Second)
	save(generated)
	if got := read(); got.Topic != manual.Topic || got.OpenQuestions != "" ||
		got.Agreements != generated.Agreements || got.NextStep != generated.NextStep || got.Risk != generated.Risk {
		t.Fatalf("same-message generation did not merge manual edits: %+v", got)
	}

	staleForm := manual
	staleForm.Agreements = "Manual agreement"
	staleForm.BaseGeneratedAt = &manual.GeneratedAt
	staleForm.GeneratedAt = generated.GeneratedAt.Add(time.Second)
	if err := summaries.Upsert(ctx, 1, staleForm); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("stale form at the same message: got %v, want conflict", err)
	}
	freshForm := read()
	if freshForm.Agreements != generated.Agreements || freshForm.NextStep != generated.NextStep ||
		!freshForm.GeneratedAt.Equal(generated.GeneratedAt) {
		t.Fatalf("stale form changed current summary: %+v", freshForm)
	}
	base := freshForm.GeneratedAt
	freshForm.Agreements = staleForm.Agreements
	freshForm.BaseGeneratedAt = &base
	freshForm.GeneratedAt = staleForm.GeneratedAt
	freshForm.ManualEdit = true
	save(freshForm)

	// Previous versions accepted arbitrary markers, even above all local IDs.
	if _, err := db.ExecContext(ctx, `UPDATE chat_summaries SET last_message_id = 999999 WHERE chat_id = 40`); err != nil {
		t.Fatal(err)
	}
	generated.LastMessageID = 12
	generated.NextStep = "Send signed copy"
	generated.GeneratedAt = freshForm.GeneratedAt.Add(time.Second)
	save(generated)
	lateGeneration := generated
	lateGeneration.LastMessageID = 11
	lateGeneration.NextStep = "Old AI step"
	save(lateGeneration)
	if err := summaries.Upsert(ctx, 1, manual); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("stale manual edit: got %v, want conflict", err)
	}
	if got := read(); got.LastMessageID != 12 || got.Topic != manual.Topic ||
		got.OpenQuestions != "" || got.NextStep != generated.NextStep || got.Agreements != freshForm.Agreements {
		t.Fatalf("new-message generation or late save changed protected state: %+v", got)
	}

	firstManual := domain.ChatSummary{ChatID: 41, Topic: "Manual first topic", ManualEdit: true}
	firstManual.BaseGeneratedAt = &base
	if err := summaries.Upsert(ctx, 1, firstManual); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("versioned edit of missing summary: got %v, want conflict", err)
	}
	firstManual.BaseGeneratedAt = nil
	save(firstManual)
	generated.ChatID = 41
	generated.LastMessageID = 13
	save(generated)
	got, err := summaries.GetByChatID(ctx, 1, 41)
	if err != nil {
		t.Fatal(err)
	}
	if got.Topic != firstManual.Topic || got.OpenQuestions != generated.OpenQuestions ||
		got.Agreements != generated.Agreements || got.NextStep != generated.NextStep || got.Risk != generated.Risk {
		t.Fatalf("initial manual creation blocked generation of unset fields: %+v", got)
	}
}
