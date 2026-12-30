---
name: zone-handler-api
description: Development skill for GO_server HTTP handlers in internal/handler/. Enforces thin Gin handlers, verified project helpers, non-nil JSON lists, and httptest coverage.
---

# Zone Coder: HTTP Handler & Wiring (`GO_server`)

Apply these rules to this part of the task. Codex can combine relevant skills and delegate independent work with explicit file ownership under `AGENTS.md`. Only a formal pipeline Coder is limited to one zone and needs a Research Brief and the handoff below. Follow the task's review and testing requirements, including focused tests for local changes.

## Formal Coder scope and zone rules

- **Owned Paths:** only files explicitly assigned under `internal/handler/`, including `*_test.go`.
- **Forbidden:**
  - Never write SQL queries, import `sqlx`/`pgx`, or implement business/domain rules inside handlers.
  - A formal Coder hands off work outside the assigned files. Changes to `cmd/` or `internal/config/` require `BLOCKED` and a human decision.
  - Never return fake `200`/`201` responses or mock fallback data when a usecase fails.

## Pre-Flight Check

1. Verify the task requirements and local contracts. In the full pipeline, confirm RFC Block 4 (exact HTTP routes, query params, request/response schemas, status codes) and Research Brief.
2. Compare `InitRoutes` in `handler.go` with `api/openapi.yaml`, `frontend/src/api/` and endpoint tests. Report drift. Changes outside this zone require explicit scope.

## Zone Rules & Repository Standards

- **Thin Gin Handlers:** Parse path/query/JSON inputs -> call usecase with `c.Request.Context()` -> map errors -> write JSON response.
- **Identity:** Use `requestAuth`, `requestCompany` and `createCompanyID` from `middleware.go`. Claims take precedence over query/body IDs. Preserve request context for `domain.ManagerEmployee`. Without claims, required auth rejects the request. Only optional auth permits the owner fallback via `parseCompanyID` (query, default 1) or positive create-body ID. This fallback provides no tenant isolation.
- **Authorization:** Preserve `RequireRole`, no-store and access logging where applicable. Owner-only `/analytics/metrics/*` covers query, history, chats, widgets and notifications. `GET /metrics` serves Prometheus.
- **Dedicated Request Structs:** Define explicit request structs (e.g., `createXRequest`, `updateXRequest`) instead of binding directly onto `domain.*` structs. Validate malformed JSON or invalid path IDs and return `400 Bad Request`.
- **Unified Error Mapping:** Use `handleUsecaseError` from `handler.go` for shared mappings.
  - `errAuthenticationRequired` -> `401`, `domain.ErrBadGateway` -> `502`, `domain.ErrUnavailable` -> `503`
  - `domain.ErrValidation` -> `400`
  - `domain.ErrForbidden` -> `403`
  - `domain.ErrNotFound` -> `404`
  - `domain.ErrConflict` -> `409`
  - Unmapped errors -> `500` (with generic `"internal server error"` — never leak raw DB errors or stack traces).
  - If an optional integration (Telegram/AI) is disabled by config, return `503 Service Unavailable` when required by the contract.
- **JSON Safety:**
  - Empty collections must serialize as `[]`, never `null`.
  - Exclude stored Telegram sessions and passwords. Return tokens only under explicit issuance contracts such as login and registration (`auth.go`). Never log tokens.
- **Route Organization:** Group new endpoints cleanly in `InitRoutes()` (`internal/handler/handler.go`); place large feature handlers in dedicated files (mirror `internal/handler/alert.go`, `internal/handler/chat_analytics.go`).
- **Mandatory `httptest` Coverage:** For every new or modified endpoint, add tests in `internal/handler/*_test.go` covering:
  - Happy path (`200`/`201`) and empty list returning `[]`
  - Invalid path ID / JSON (`400`)
  - Spoofed company IDs, missing claims, owner/manager scope, disabled-auth fallback and applicable `401`, `403`, `404`, `409`, `502`, `503` responses

## Full Pipeline Only — Coder Handoff Format

Use the complete handoff from `docs/agents/roles/coder.md` and include the following details. Coder cannot declare readiness. Independent Reviewer and Tester follow.

- **Changed Files:** exact list of created/modified files.
- **RFC Contract Check:** table/list confirming each route, status code, and payload matches RFC Block 4.
- **Tests Added/Updated:** exact `httptest` test names and scenarios.
- **Status:** `HANDOFF` (or `BLOCKED` with the unmet precondition)
