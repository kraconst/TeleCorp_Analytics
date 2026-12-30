---
name: zone-storage-postgres
description: Development skill for GO_server PostgreSQL repositories (internal/storage/postgres/). Enforces sqlx conventions, verified project error mapping, transactions with FOR UPDATE, explicit column lists, and non-nil slices.
---

# Zone Coder: PostgreSQL Storage (`GO_server`)

Apply these rules to this part of the task. Codex can combine relevant skills and delegate independent work with explicit file ownership under `AGENTS.md`. Only a formal pipeline Coder is limited to one zone and needs a Research Brief and the handoff below. Follow the task's review and testing requirements, including focused tests for local changes.

## Formal Coder scope and zone rules

- **Owned Paths:** `internal/storage/postgres/*.go` (implementation and `*_test.go`).
- **Forbidden:**
  - A formal Coder hands off work outside the assigned files. Changes to `cmd/` or `internal/config/` require `BLOCKED` and a human decision.
  - Never put business rules or HTTP logic in storage; storage only persists, queries, locks, and maps DB errors.

## Pre-Flight Check

1. Verify the task requirements and local contracts. In the full pipeline, confirm the active RFC, Research Brief, and target interface in `internal/usecase/interfaces.go`.
2. Verify every table and column name against `migrations/*.up.sql` and `db` tags in `internal/domain/`.

## Zone Rules & Repository Standards

- **Scope:** Constrain reads, joins and writes by company and applicable manager assignments. Test foreign IDs, reassignment and confirmed personal chat exclusion. In `search.go`, recheck indexed candidates against current PostgreSQL data before exposing results.
- **Metrics:** Check `custom_metrics.go` and `metric_filters.go` for company-local day boundaries and assignment intervals [from_time, to_time) at event time. Test overlaps, DST, drill-down consistency, notification deduplication and per-user reads.
- **Queue:** In `summary_queue.go` preserve atomic enqueue with message changes, `FOR UPDATE OF j SKIP LOCKED`, lease renewal/expiry and revision checks. Test concurrent claims, stale completion, new messages and personal confirmation in `summary_queue_test.go`.
- **Driver & Parameterization:** Use `github.com/jmoiron/sqlx` (`QueryRowContext`, `ExecContext`, `GetContext`, `SelectContext`) with positional `$1, $2, ...` placeholders. Always pass `ctx`.
- **Explicit Column Lists:** Never use `SELECT *`. Explicitly enumerate columns matching `internal/domain/` `db` tags. On list queries for `accounts`, omit heavy/sensitive session bytes via `NULL::bytea AS session` (mirror `internal/storage/postgres/account.go`).
- **Mandatory Error Mapping:**
  - Use `mapPgError` in `errors.go` for writes (`23505` → `ErrConflict`, `23503` → `ErrNotFound`).
  - On single-row reads (`GetContext` / `Scan`), map `sql.ErrNoRows` to `domain.ErrNotFound`; preserve the project's mappings for conflict and foreign-key errors.
  - Never swallow errors with `_` (except documented `defer tx.Rollback()`).
- **Transactions & Locking:**
  - Any operation modifying 2+ tables or performing read-modify-write must use `tx, err := s.db.BeginTxx(ctx, nil)`, `defer tx.Rollback()`, and `tx.Commit()` (mirror `internal/storage/postgres/account.go`).
  - Lock rows with `FOR UPDATE` when preventing race conditions on state transitions or active assignments.
- **Non-Nil Slices & Deterministic Ordering:**
  - Always initialize list results with `items := make([]domain.T, 0)` so JSON serialization never produces `null`.
  - Always include a deterministic `ORDER BY` (and `LIMIT`/`OFFSET` when paginated).
- **Timestamps:** Normalize defaulted timestamps with `time.Now().UTC()`.
- **Tests:** Add or update focused storage tests in `internal/storage/postgres/*_test.go` (mirror `account_daily_stats_test.go`, `alert_test.go`, `chat_contact_test.go`).

## Full Pipeline Only — Coder Handoff Format

Use the complete handoff from `docs/agents/roles/coder.md` and include the following details. Coder cannot declare readiness. Independent Reviewer and Tester follow.

- **Changed Files:** exact list of created/modified files.
- **RFC Compliance:** mapping of each method to RFC requirements and `interfaces.go`.
- **Tests Added/Updated:** exact test names and covered cases.
- **Status:** `HANDOFF` (or `BLOCKED` with the unmet precondition)
