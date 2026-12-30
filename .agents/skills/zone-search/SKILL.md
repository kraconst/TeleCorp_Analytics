---
name: zone-search
description: Implement or test TeleCorp OpenSearch full-text and vector queries, access filters, index mappings, bulk writes and search adapter errors in internal/search/opensearch. Trace hybrid search and reindex impacts across layers.
---

# OpenSearch

Start with the failing query, indexing operation or regression test. Read `internal/search/opensearch/search.go`, `index.go` or `client.go` as applicable. Compare with `internal/usecase/search.go` and the domain filter and hit types before editing.

## Scope

A formal Coder edits only assigned Go files and tests in `internal/search/opensearch/`. For ordinary cross-layer work combine the relevant skills under AGENTS.md. Route ranking, hybrid fusion, authorization, auto fallback and reindex orchestration to zone-usecase. Route authoritative SQL and rehydration queries to zone-storage-postgres, embedding generation and masking to zone-integrations, shared types to zone-domain-migrations and HTTP to zone-handler-api. Escalate wiring or configuration changes under AGENTS.md.

## Preserve behavior

- Validate company and result limits. In `searchFilters`, nil AccountIDs means no account restriction within the company. A non-nil empty list returns no hits without a request. Apply company, permitted accounts, excluded personal chats and optional chat/date filters before top K, including inside k-NN. Keep both search paths consistent.
- Treat hits as candidates. Preserve current PostgreSQL access and personal-chat checks before returning results. Verify auto fallback separately from explicit modes requiring their backends. Keep cancellation and unavailable errors distinguishable. Never log query text, vectors, credentials or raw responses.
- Check analyzer behavior for Russian morphology and hyphenated identifiers. Match vector dimensions and handle documents without vectors. Preserve stable document IDs. Check each bulk item and response count even on HTTP success. Surface partial failure to the caller.
- Masking embedding inputs does not remove raw text from the trusted index. Excluding a chat does not erase previously indexed data. Flag mapping, model or masking changes for per-company reindex planning under `docs/wave3-release.md`. Never trigger reindex or delete an index as a routine check.

## Verify

In a disposable copy with no live endpoint configured, run `go test -count=1 ./internal/search/opensearch -run '^TestSearch'` for query changes. Include relevant index and client tests for writes and failures. For live coverage use only an approved disposable node via TEST_OPENSEARCH_URL and run `go test -count=1 -v ./internal/search/opensearch`. Inspect skips and compare with `.github/ci/check-go.py`. Check affected usecase and PostgreSQL tests for cross-layer behavior.

Follow AGENTS.md for independent checks. Report commands, skips, access cases and reindex implications. In the full pipeline use the Coder handoff in `docs/agents/roles/coder.md`.
