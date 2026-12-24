package postgres

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"
)

// New establishes a connection to PostgreSQL and verifies it with a ping.
func New(dsn string) (*sqlx.DB, error) {
	db, err := sqlx.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open postgres connection: %w", err)
	}

	// Настройки пула соединений
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(15 * time.Minute)
	// Соединения, простоявшие дольше 5 минут, закрываются: запрос после паузы
	// не получит устаревшее соединение, разорванное базой или сетью.
	db.SetConnMaxIdleTime(5 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	return db, nil
}

// RunMigrations applies all *.up.sql files from migrationsDir in alphabetical order.
func RunMigrations(ctx context.Context, db *sqlx.DB, migrationsDir string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Получаем выделенное TCP-соединение из пула, так как advisory_lock привязан к конкретной сессии
	conn, err := db.Connx(ctx)
	if err != nil {
		return fmt.Errorf("acquire dedicated connection for migrations: %w", err)
	}
	defer conn.Close()

	const migrationLockID = 847291038
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("SELECT pg_advisory_lock(%d)", migrationLockID)); err != nil {
		return fmt.Errorf("acquire migration advisory lock: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.ExecContext(unlockCtx, fmt.Sprintf("SELECT pg_advisory_unlock(%d)", migrationLockID))
	}()

	entries, err := os.ReadDir(migrationsDir)
	if err != nil {
		return fmt.Errorf("read migrations directory: %w", err)
	}

	var upFiles []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".up.sql") {
			upFiles = append(upFiles, e.Name())
		}
	}
	sort.Strings(upFiles)

	// Создаем таблицу миграций, если её нет
	_, err = conn.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version VARCHAR(255) PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
	`)
	if err != nil {
		return fmt.Errorf("create schema_migrations table: %w", err)
	}

	// These local Wave 3 migrations shipped under different filenames in
	// development. Move only their exact ledger entries under the same lock.
	renamed := map[string]string{
		"000021_custom_alert_rules.up.sql":       "000017_custom_alert_rules.up.sql",
		"000022_suggested_chat_tags.up.sql":      "000018_suggested_chat_tags.up.sql",
		"000023_confirmed_personal_chats.up.sql": "000019_confirmed_personal_chats.up.sql",
	}
	for _, file := range upFiles {
		if previous, ok := renamed[file]; ok {
			// One atomic statement also handles databases with both names.
			_, err := conn.ExecContext(ctx, `
				WITH legacy AS (
					DELETE FROM schema_migrations WHERE version = $1 RETURNING applied_at
				)
				INSERT INTO schema_migrations (version, applied_at)
				SELECT $2, applied_at FROM legacy
				ON CONFLICT (version) DO UPDATE
				SET applied_at = LEAST(schema_migrations.applied_at, EXCLUDED.applied_at)
			`, previous, file)
			if err != nil {
				return fmt.Errorf("rename migration %s to %s: %w", previous, file, mapPgError(err))
			}
		}
		var count int
		err := conn.GetContext(ctx, &count, "SELECT COUNT(*) FROM schema_migrations WHERE version = $1", file)
		if err != nil {
			return fmt.Errorf("check migration version %s: %w", file, err)
		}
		if count > 0 {
			continue
		}

		content, err := os.ReadFile(filepath.Join(migrationsDir, file))
		if err != nil {
			return fmt.Errorf("read migration file %s: %w", file, err)
		}

		tx, err := conn.BeginTxx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin tx for migration %s: %w", file, err)
		}

		if _, err := tx.ExecContext(ctx, string(content)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("execute migration %s: %w", file, err)
		}

		if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", file); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %s: %w", file, err)
		}

		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %s: %w", file, err)
		}
	}

	return nil
}
