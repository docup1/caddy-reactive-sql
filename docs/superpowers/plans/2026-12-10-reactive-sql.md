# Reactive SQL Gateway Implementation Plan

**Goal:** Implement and verify the Caddy plugin described in SPEC.md, including all AC-01–AC-24.
**Architecture:** A generation-scoped Caddy app owns a pgx pool and SSE registry; SQL HTTP handlers execute bounded transactions and notify registered streams after commit. Stream groups schedule bounded read-only refreshes and deliver complete snapshots.
**Tech Stack:** Go, Caddy 2, pgx/v5, PostgreSQL, Docker Compose.
**Spec:** SPEC.md

## Global Constraints

- Honor the specification's Caddyfile and JSON configuration, transaction ordering, isolation and result limits.
- Private SSE by default; no authentication implementation; maximum stream lifetime defaults to five minutes.
- All acceptance criteria AC-01–AC-24 must pass; use real PostgreSQL in integration tests.
- Use the user-provided Go module path once supplied.

## Review Focus

- A trigger during a running initial query must not disappear.
- Overlapping configuration generations must propagate late commits.
- Uncertain commit outcomes must not be retried and must invalidate streams.
- Slow subscribers and cancelled requests must not hold pool connections.
- Result limits, duplicate columns, invalid types, and ambiguous targets fail before success.

## Tasks

1. Establish Go module, Caddy module registration, config parsing and validation. Test Caddyfile/JSON adaptation, per-site target resolution and invalid configurations.
2. Implement typed request parameter extraction, bounded JSON, SQL validation, safe result encoding and PostgreSQL pool lifecycle. Test invalid inputs and precise wire values.
3. Implement transaction execution, retry/timeout semantics, error mapping and SQL handler. Test rollback, commit ordering, uncertain outcomes and limit enforcement using PostgreSQL.
4. Implement SSE registry, grouping, scheduler, refresh concurrency, debounce, distinct, subscriber backpressure and error handling. Test initial races, triggers during refresh, reconnect, groups and resource cleanup.
5. Implement cross-generation invalidation, shutdown, logging and metrics. Test reload overlap and cancellation with real Caddy and PostgreSQL.
6. Add complete example, documentation and CI. Run gofmt, go vet, go test -race, integration acceptance suite, xcaddy build, caddy adapt and caddy validate.
