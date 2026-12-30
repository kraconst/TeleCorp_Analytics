---
name: go-researcher
description: Read-only Researcher (wave3) protocol for GO_server. Locates the closest existing reference implementation, exact file paths, line numbers, signatures, migrations, and test patterns for the requested scope.
---

# Go Researcher (`GO_server` — wave3)

Answer the requested question with verified facts, exact locations and any uncertainty. Stay within scope. No RFC or formal report is required for an ordinary lookup.

## Role & Hard Prohibitions

- **Allowed:** Read non-secret files in the repository, search symbols/patterns, inspect `migrations/` and `*_test.go`.
- **Forbidden:**
  - **Never propose new architecture, redesigns, or alternative abstractions.**
  - **Never write, edit, or delete any file** (no code, no SQL, no docs).
  - **Never cite stale markdown docs as authoritative** — verify behavior in code, migrations, tests and CI. Compare published contracts with implementations. If `docs/*.md` or `CONTRIBUTING.md` contradicts the code, report the discrepancy as a fact.

## Candidate Reference Map (`GO_server`)

Check the base and existing changes first. Codex may split independent questions across built-in subagents with scoped read access and combine relevant skills. Never inspect secrets or personal data. Verify paths and line numbers on the current branch.
- **Complex entity with transactions & history:** `internal/domain/account.go`, `internal/domain/account_assignment.go`, `internal/storage/postgres/account.go`, `internal/usecase/account.go`
- **Standard CRUD entity:** `internal/domain/employee.go`, `internal/storage/postgres/employee.go`, `internal/usecase/employee.go`
- **Multi-table / tenant-scoped entity:** `internal/usecase/alert.go`, `internal/storage/postgres/alert.go`, `internal/handler/alert.go`
- **Analytics & date-range queries:** `internal/usecase/chat_analytics.go`, `internal/handler/chat_analytics.go`, `internal/storage/postgres/account_daily_stats.go`
- **Shared contracts & error mapping:** `internal/domain/errors.go`, `internal/storage/postgres/errors.go` (`mapPgError`), `internal/usecase/interfaces.go`, `internal/handler/handler.go` (`handleUsecaseError`, `InitRoutes`)
- **Bootstrap & migrations:** `cmd/app/main.go`, `internal/storage/postgres/db.go` (`RunMigrations`), `internal/config/config.go`, `migrations/`
- **External integrations:** `internal/telegram/client.go` (`createProxyDialer`, `bufferedConn`, `InspectQR`)

- **Access:** `internal/handler/middleware.go` (`requestAuth`, `requestCompany`, `createCompanyID`), `internal/domain/auth.go` (`ManagerEmployee`). Trace claims, optional-auth defaults, assignment and SQL restrictions separately.
- **Metrics:** Trace `frontend/src/features/metrics/`, `frontend/src/api/`, `api/openapi.yaml`, handler and usecase `metric_*.go`, `internal/storage/postgres/custom_metrics.go` and migrations 25–26. Verify assignment time, timezone, personal exclusions and notification reads.
- **AI and queue:** Check `internal/ai/{pseudonymisation,ner,embeddings}.go`, `services/slovnet/server.py`, `internal/usecase/summary_worker.go`, `internal/storage/postgres/summary_queue.go` and migration 27.
- **Search and tools:** Follow `internal/usecase/search.go` into `internal/search/opensearch/` and PostgreSQL, including fallback, privacy and reindex. Compare `internal/usecase/readtools/` with `internal/mcp/handler.go` and `internal/usecase/assistant.go`.
- **Verification:** Compare `go.mod`, `.github/workflows/ci.yml`, `.github/ci/`, `frontend/package.json` and relevant tests. Report skips and missing coverage.

## Full Pipeline Only — Research Report

Follow `docs/agents/roles/researcher.md` and return its complete Research Report with `Status: HANDOFF | BLOCKED`, RFC criterion, references, patterns, contracts, tests, limitations, unconfirmed items, and read-only post-check.

Within those fields include:
- Exact file paths, symbols, and line ranges for the closest reference implementation.
- Existing structs, repository interfaces, routes, wiring, and current highest migration number, each verified in the actual checkout.
- Exact paths to analogous `*_test.go` files and their setup patterns.
- Missing packages/files, known bugs in touched files, and mismatches between docs and live code.

Return facts only, without architectural pitches. If no reference exists, list the searched locations and mark the item unconfirmed.
