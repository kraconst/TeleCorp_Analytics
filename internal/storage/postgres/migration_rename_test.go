package postgres_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func TestRunMigrationsRenamesWave3VersionsPostgres(t *testing.T) {
	ctx, db := newAuthTestDB(t)
	dir := t.TempDir()
	copyMigration := func(source, target string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", source))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, target), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func() {
		t.Helper()
		if err := postgres.RunMigrations(ctx, db, dir); err != nil {
			t.Fatal(err)
		}
	}
	const alerts = "000005_create_alerts.up.sql"
	copyMigration(alerts, alerts)
	renames := [][2]string{
		{"000017_custom_alert_rules.up.sql", "000021_custom_alert_rules.up.sql"},
		{"000018_suggested_chat_tags.up.sql", "000022_suggested_chat_tags.up.sql"},
		{"000019_confirmed_personal_chats.up.sql", "000023_confirmed_personal_chats.up.sql"},
	}
	for _, pair := range renames {
		copyMigration(pair[1], pair[0])
	}
	run()
	// Replaying the original custom alerts migration would reject this row.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO companies (id, name) VALUES (1, 'Test');
		INSERT INTO alerts (company_id, chat_id, type) VALUES (1, 1, 'personal_chat');
		UPDATE schema_migrations SET applied_at = '2026-01-01T00:00:00Z';
		INSERT INTO schema_migrations (version, applied_at)
		VALUES ('000022_suggested_chat_tags.up.sql', '2026-02-01T00:00:00Z');
	`); err != nil {
		t.Fatal(err)
	}
	for _, pair := range renames {
		if err := os.Rename(filepath.Join(dir, pair[0]), filepath.Join(dir, pair[1])); err != nil {
			t.Fatal(err)
		}
	}
	const imports = "000018_account_first_imports.up.sql"
	copyMigration(imports, imports)
	run()
	run()

	var versions []string
	if err := db.SelectContext(ctx, &versions, `
		SELECT version FROM schema_migrations
		WHERE applied_at = '2026-01-01T00:00:00Z' ORDER BY version
	`); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(versions, []string{alerts, renames[0][1], renames[1][1], renames[2][1]}) {
		t.Fatalf("unexpected migration history: %v", versions)
	}
	var ok bool
	if err := db.GetContext(ctx, &ok, `
		SELECT (SELECT count(*) FROM schema_migrations) = 5
			AND EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)
			AND EXISTS (SELECT 1 FROM alerts WHERE type = 'personal_chat' AND resolved_at IS NULL)
	`, imports); err != nil || !ok {
		t.Fatalf("expected new imports migration and preserved personal alert: ok=%v err=%v", ok, err)
	}
}
