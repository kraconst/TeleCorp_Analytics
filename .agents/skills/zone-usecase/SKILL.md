---
name: zone-usecase
description: Development skill for GO_server business logic (internal/usecase/ including readtools, summary jobs, metrics and search). Enforces repository interfaces, input validation, strict company_id isolation, IsActive checks, UTC timestamps, and mock-based unit tests.
---

# Zone Coder: Usecase / Business Logic (`GO_server`)

Apply these rules to this part of the task. Codex can combine relevant skills and delegate independent work with explicit file ownership under `AGENTS.md`. Only a formal pipeline Coder is limited to one zone and needs a Research Brief and the handoff below. Follow the task's review and testing requirements, including focused tests for local changes.

## Formal Coder scope and zone rules

- **Owned Paths:** `internal/usecase/` recursively, including `readtools/` (including `internal/usecase/interfaces.go` and `*_test.go`).
- **Forbidden:**
  - Never import `github.com/gin-gonic/gin`, `net/http`, `github.com/jmoiron/sqlx`, `github.com/jackc/pgx/v5`, `database/sql`, or `github.com/gotd/td` in `internal/usecase/`.
  - A formal Coder hands off work outside the assigned files. Changes to `cmd/` or `internal/config/` require `BLOCKED` and a human decision.
  - Never hardcode `companyID = 1` or `employeeID = 1` in business logic.

## Pre-Flight Check

1. Verify the task requirements and local contracts. In the full pipeline, confirm the active RFC (Blocks 2 & 3) and Research Brief.
2. Check existing contracts in `internal/usecase/interfaces.go` before adding new methods or interfaces (`TelegramSyncClient`, `ChatSummarizer`, etc.).

## Zone Rules & Repository Standards

- **Interfaces:** Use domain types and narrow interfaces. Check `interfaces.go` and feature-local contracts. MCP and assistant share `readtools/catalog.go`, `input.go`, `tools.go` and `result.go`. Preserve read-only operations, trusted caller context, validation, limits and safe clipping. Test both consumers. `internal/mcp/` needs separate explicit scope.
- **Metrics:** Align preview, history and chat lists by assignment at event time and company timezone. Test owner permissions, notification deduplication and read markers in `metric_notification_test.go`.
- **Summaries:** Check `chat_summary.go` and `summary_worker.go` for personal exclusion, lease renewal, cancellation, retry and revision changes during work.
- **Search:** In `search.go` keep explicit mode errors distinct from `auto` degradation to full-text on vector failure or PostgreSQL on index failure. Preserve cancellation, effective mode, degraded flag, PostgreSQL recheck, personal exclusion and access logs.
- **Input Validation First:** Validate all IDs (`> 0`), required strings (trimmed), enums, date ranges, and pagination bounds before touching repositories. Return wrapped `domain.ErrValidation` (`fmt.Errorf("%w: ...", domain.ErrValidation)`).
- **Strict Tenant Isolation (`company_id` / IDOR Prevention):**
  - Always verify that the target entity (or its owning account/chat) belongs to the caller's `companyID` **before** returning data or executing any mutation.
  - Preserve `domain.ManagerEmployee(ctx, companyID)` scope. Missing claims yield no employee filter, so verify upstream authorization. Reject mismatches and unbound managers. Preserve contract-specific `ErrForbidden` or scoped `ErrNotFound`.
- **Active Entity Checks:** When assigning or operating on employees/accounts, verify `IsActive` (and valid status transitions) before mutating state.
- **UTC & Non-Nil Slices:**
  - Default timestamps using `time.Now().UTC()`.
  - Guard returned slices (`if items == nil { items = make([]domain.T, 0) }`) so callers never receive `nil`.
- **Error Wrapping:** Preserve domain error sentinels with `%w` so `errors.Is` works with the handler's verified error-mapping mechanism. Never swallow errors.
- **Mandatory Unit Tests:** Add table-driven or focused unit tests in `internal/usecase/<entity>_test.go` using in-memory mocks of `interfaces.go` covering at minimum:
  1. Happy path
  2. Validation failure (`domain.ErrValidation`)
  3. Missing entity (`domain.ErrNotFound`)
  4. Cross-company and cross-manager denial according to the contract
  5. Idempotency / caching / conflict edge cases from the task or RFC Block 2

## Full Pipeline Only — Coder Handoff Format

Use the complete handoff from `docs/agents/roles/coder.md` and include the following details. Coder cannot declare readiness. Independent Reviewer and Tester follow.

- **Changed Files:** exact list of created/modified files.
- **RFC Compliance:** mapping of implemented rules to RFC Blocks 2 & 3.
- **Tests Added/Updated:** exact test names and edge cases covered.
- **Status:** `HANDOFF` (or `BLOCKED` with the unmet precondition)
