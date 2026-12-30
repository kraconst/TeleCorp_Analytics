---
name: zone-domain-migrations
description: Development skill for GO_server domain models and SQL migrations (internal/domain/ and migrations/). Enforces sequential idempotent migrations, constraints, indexes, and zero-dependency domain structs.
---

# Zone Coder: Domain & Migrations (`GO_server`)

Apply these rules to this part of the task. Codex can combine relevant skills and delegate independent work with explicit file ownership under `AGENTS.md`. Only a formal pipeline Coder is limited to one zone and needs a Research Brief and the handoff below. Follow the task's review and testing requirements, including focused tests for local changes.

## Formal Coder scope and zone rules

- **Owned Paths:** `internal/domain/*.go`, `migrations/*.up.sql`, `migrations/*.down.sql`.
- **Forbidden:**
  - A formal Coder hands off work outside the assigned files. Changes to `cmd/` or `internal/config/` require `BLOCKED` and a human decision.
  - Never import `sqlx`, `pgx`, `database/sql`, `gin`, `net/http`, or external SDKs inside `internal/domain/`.

## Pre-Flight Check

1. Verify the task requirements and local contracts. In the full pipeline, confirm the active RFC (Blocks 3 & 5) and Research Brief.
2. For schema changes, check the current highest migration number in `migrations/` on the actual base. On wave3, check `000025_custom_metrics`, `000026_metric_notifications` and `000027_summary_jobs` for widget ownership, active notification uniqueness, per-user reads and job leases. Use the next sequential 6-digit number and verify no duplicate prefix exists; coordinate numbering across concurrent branches.

## Zone Rules & Repository Standards

### SQL Migrations (`migrations/`)
- **Paired files:** Always create both `NNNNNN_<snake_case>.up.sql` and `NNNNNN_<snake_case>.down.sql`.
- **Migration runner and idempotency:** `RunMigrations` in `internal/storage/postgres/db.go` applies ordered up files with an advisory lock, transactions and `schema_migrations`. Preserve legacy version mapping for 21–23 (`migration_rename_test.go`). Test fresh install, upgrade, rollback and reapply only on disposable PostgreSQL.
  - Where compatible with the verified runner and agreed requirements, use idempotent guards such as `CREATE TABLE IF NOT EXISTS`, `CREATE INDEX IF NOT EXISTS`, and `ALTER TABLE ... ADD COLUMN IF NOT EXISTS`.
  - Guard constraints using the closest verified migration pattern in the current base; do not invent a baseline or duplicate constraint names.
- **Constraints & Indexes:**
  - Enforce domain enums with explicit `CHECK` constraints (e.g., `chk_accounts_status`).
  - Enforce tenant/entity uniqueness with `UNIQUE` constraints or partial unique indexes (`WHERE to_time IS NULL`, `WHERE resolved_at IS NULL`).
  - Add indexes for every frequent filter, join, or sort key (`company_id`, `chat_id`, `account_id`, `telegram_message_id`, timestamps).
- **Symmetric `.down.sql`:** Drop indexes, constraints, columns, and tables in strict reverse dependency order using `IF EXISTS`, following a verified migration from the current base.

### Domain Models (`internal/domain/`)
- Preserve `ManagerEmployee` in `auth.go` and verify `metric_preview.go`, `search.go` and `assistant.go` contracts with focused domain tests. Keep confirmed personal content out of exposed data.
- **Zero external dependencies:** Only Go standard library (e.g., `time`, `errors`).
- **Struct tags:** Every persisted field must have matching `json:"..."` and `db:"..."` tags with `db` matching the SQL column or alias and `json` matching the public contract.
- **Sensitive fields:** Hide stored credentials and Telegram sessions from JSON serialization using `json:"-"` (mirror `Session []byte \`json:"-" db:"session"\`` in `internal/domain/account.go`). Keep token issuance confined to explicit response contracts and out of logs.
- **Domain errors:** Reuse sentinel errors in `internal/domain/errors.go` (`ErrNotFound`, `ErrForbidden`, `ErrConflict`, `ErrValidation`). Add new sentinels only as required by the task or RFC Block 3.

## Full Pipeline Only — Coder Handoff Format

Use the complete handoff from `docs/agents/roles/coder.md` and include the following details. Coder cannot declare readiness. Independent Reviewer and Tester follow.

- **Changed Files:** exact list of created/modified files.
- **RFC Compliance:** mapping of each change to RFC Block 3 / Block 5 items.
- **Next Zone Needed:** downstream zone(s) that should pick up the new models/schema (typically `zone-storage-postgres`).
- **Status:** `HANDOFF` (or `BLOCKED` with the unmet precondition)
