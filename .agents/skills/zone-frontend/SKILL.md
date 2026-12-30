---
name: zone-frontend
description: Implement or test TeleCorp Analytics React and TypeScript UI, routes, API client behavior and TanStack Query state under frontend/src, frontend/tests and frontend/e2e.
---

# Frontend

Start with the affected user flow. Trace the route in `frontend/src/App.tsx`, the feature in `frontend/src/features/` and its API calls in `frontend/src/api/`. Reuse nearby components, styles, labels and tests. Check `frontend/src/components/layout/AppShell.tsx` when changing navigation.

## Scope

A formal Coder edits only assigned files under `frontend/src/`, `frontend/tests/` and `frontend/e2e/`. Keep manifests, lockfiles, build configuration and Docker outside this zone. In ordinary work combine applicable skills under AGENTS.md. Compare API changes with `api/openapi.yaml` and `internal/handler/handler.go`. Route Go handlers to zone-handler-api and flag contract changes separately.

## Preserve behavior

- Use `apiRequest` and `ApiError` in `frontend/src/api/client.ts`. The client supplies the /api prefix. Preserve cancellation, timeouts and unauthorized handling. Keep labels and errors suitable for Russian-speaking users. Do not render raw server errors, credentials or private payloads.
- Scope query keys to the actual data filters and identity where needed. Invalidate affected lists and details after mutations. Check late responses, account changes and cross-tab logout against `frontend/src/context/DevSessionContext.tsx` (cancel and clear cached queries). Never show previous-session data while loading.
- Check both direct navigation and visible controls for each role. For example, managers visiting /metrics are redirected to /chats. The server enforces permissions independently. Preserve company-local dates and current filters on metric drill-down.
- Cover loading, empty, error, retry and success states as applicable. Verify keyboard focus, accessible names and narrow layouts. Clean up polling and subscriptions on unmount.

## Verify

Use a prepared disposable copy with existing dependencies and synthetic fixtures. From `frontend/`, run a related Vitest file (e.g. `npm test -- --run tests/PersonalMetrics.test.tsx` for personal metrics), `npm run typecheck` and `npm run lint` as applicable. Run `npm run build` before Playwright because `frontend/playwright.config.ts` uses Vite preview. For navigation and permissions use Playwright, e.g. `npm run e2e -- e2e/metrics.spec.ts`. Distinguish mocked requests from real API coverage.

For identity changes check `frontend/tests/client.test.ts` and `frontend/e2e/tokens.spec.ts` (delayed storage events). If the role cannot run npm, hand off to an authorized isolated environment or obtain CI results for the exact revision and required checks. Report BLOCKED for missing mandatory evidence. Never broaden permissions to run tests.

Follow AGENTS.md for independent checks. Report changed files, observed behavior, commands and gaps. In the full pipeline use the Coder handoff in `docs/agents/roles/coder.md`.
