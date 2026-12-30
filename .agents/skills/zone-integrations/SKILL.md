---
name: zone-integrations
description: Development skill for GO_server external integrations in internal/telegram/ and internal/ai/. Enforces interface isolation, Slovnet pseudonymisation, embeddings, context timeouts, FLOOD_WAIT/429 handling, graceful degradation, and secret safety.
---

# Zone Coder: External Integrations (`GO_server`)

Apply these rules to this part of the task. Codex can combine relevant skills and delegate independent work with explicit file ownership under `AGENTS.md`. Only a formal pipeline Coder is limited to one zone and needs a Research Brief and the handoff below. Follow the task's review and testing requirements, including focused tests for local changes.

## Formal Coder scope and zone rules

- **Owned Paths:** only explicitly assigned files under `internal/telegram/` or `internal/ai/`, including `*_test.go`.
- **Forbidden:**
  - A formal Coder hands off work outside the assigned files. Changes to `cmd/` or `internal/config/` require `BLOCKED` and a human decision.
  - Never leak `gotd/td` or LLM HTTP types into `internal/usecase/` — implement interfaces declared in `internal/usecase/interfaces.go`.
  - Never log API keys, auth tokens, 2FA passwords, raw MTProto `accounts.session` bytes, or client phone numbers.

## Pre-Flight Check

1. Verify the task requirements and local contracts. In the full pipeline, confirm the active RFC and Research Brief.
2. Check transport code and config patterns verified in the checkout. Reading `internal/config/config.go` is allowed for context, but editing it remains an integration blocker.

## Zone Rules & Repository Standards

### General Integration Invariants
- **Graceful Degradation by Default:** If optional credentials (`TELEGRAM_API_ID`/`TELEGRAM_API_HASH` or `AI_API_KEY`) are unset, `config.Must()` and server startup **must not crash**. Log clearly that the integration is disabled and return a typed error so handlers return `503 Service Unavailable`.
- **Timeouts & Cancellation:** Every outbound RPC or HTTP call must derive from the caller's `context.Context` with an explicit timeout (`AI_TIMEOUT`, per-RPC timeout). Always close response bodies (`defer resp.Body.Close()`).
- **No Unbounded Goroutines:** Background workers/queues must respect `ctx.Done()` and support graceful shutdown.

### Telegram MTProto (`internal/telegram/`)
- **Reuse Existing Proxy Transport:** Always reuse `createProxyDialer` and `bufferedConn` from `internal/telegram/client.go` (`TELEGRAM_PROXY`, `USE_PROXY` / `TELEGRAM_NO_PROXY`) — never rewrite proxy dialing from scratch. Keep `cmd/telegram-dev` compatibility intact.
- **Scope & Pagination:** Sync only private user dialogs (`PeerUser`), skipping groups, channels, and bots. Paginate `MessagesGetDialogs` (`OffsetDate`, `OffsetID`, `OffsetPeer`) and fetch history incrementally via `MinID`.
- **MTProto Error Handling:**
  - On `FLOOD_WAIT`, wait for the requested duration using `select` on `time.After(...)` and `ctx.Done()`.
  - Surface revoked/invalid sessions (to mark account `disconnected`) and account bans (to mark `banned`) cleanly without panicking.

### LLM / AI Adapter (`internal/ai/`)
- **Standard Library HTTP:** Implement OpenAI-compatible clients using Go's `net/http` with configured timeout — no extra third-party SDKs in `go.mod`.
- **Privacy:** Inspect `pseudonymisation.go`, `ner.go`, `prompt.go` and `assistant.go`. Preserve role/time order and size limits. Test Slovnet failure, invalid spans and oversized inputs. Never send raw sensitive data on failure or log text, prompts, vectors or reverse maps.
- **Embeddings:** In `embeddings.go`, protect full query and document inputs before rune truncation. Test sensitive spans crossing the cutoff, marker-only queries, dimensions and batch ordering. Flag reindex requirements when masking, models or mappings change. Reindex requires separate authorization.
- **Related contracts:** Check `services/slovnet/server.py` against `test_server.py`, `internal/search/opensearch/` against its live tests and `internal/mcp/handler.go` against the shared readtools catalog and tests. Changes there require explicit scope outside this formal Coder assignment.
- **Summary JSON & Validation:** Prompt for raw JSON only, safely strip accidental ```` ```json ... ``` ```` fences, unmarshal strictly, and validate all enum outputs (`Risk`: `low|medium|high`, `SuggestedStatus`, `AlertTypes`) before returning. On `429`, timeout, network failure, or malformed JSON, return an error without persisting partial/garbage data.

### Mandatory Unit Tests
- For `internal/ai/`: use `net/http/httptest.Server` to test valid JSON, fenced JSON, malformed JSON, `429 Too Many Requests`, and context timeout.
- For `internal/telegram/`: unit-test dialog/message mapping, `FLOOD_WAIT` cancellation, and session adapter behavior without requiring live Telegram credentials.

## Full Pipeline Only — Coder Handoff Format

Use the complete handoff from `docs/agents/roles/coder.md` and include the following details. Coder cannot declare readiness. Independent Reviewer and Tester follow.

- **Changed Files:** exact list of created/modified files.
- **RFC Compliance:** mapping of each adapter/config field to RFC requirements.
- **Tests Added/Updated:** exact test names and failure modes verified (`httptest`, timeout, `429`/`FLOOD_WAIT`).
- **Status:** `HANDOFF` (or `BLOCKED` with the unmet precondition)
