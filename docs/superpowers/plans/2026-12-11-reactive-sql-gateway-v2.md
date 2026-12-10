# Reactive SQL Gateway 2.0 Implementation Plan

> Inline execution of the agreed SPEC.md 2.0, with incremental tests and commits.

**Goal:** Implement the complete Caddy 2.0 contract in SPEC.md for PostgreSQL and SQLite, including models, typed sources, result variables, JSON rendering, shared transactions, resource invalidation/SSE, and endpoint caching.

**Architecture:** Keep Caddy in control of matchers, route ordering, branches, error handling, and placeholders. Add a shared database/sql adapter layer (pgx stdlib plus pure-Go SQLite), typed request/result model validation, per-request SQL state in Caddy variables/context, and middleware wrappers for transactions and caching. Preserve existing 1.x handlers only where that avoids regressions unrelated to the 2.0 contract.

**Tech stack:** Go 1.25, Caddy v2.10.2, pgx v5, database/sql, modernc.org/sqlite, Prometheus.

**Spec:** `SPEC.md` (binding; Caddyfile and adapter behavior follow the examples and rules there).

## Global constraints

- PostgreSQL and SQLite are both supported; SQLite must be pure Go.
- SQL and file paths are static administrator configuration; all client data is passed as typed bind values.
- Use one shared SQL lexer for validation and named-parameter rewriting; it must ignore quoted strings, comments, dollar-quoted bodies, and PostgreSQL `::` casts.
- Body JSON is limited to 1 MiB; SQL result data and transactional response data are limited to 4 MiB; query rows are limited to 10,000.
- SSE and local cache state are process-local; access keys isolate personal representations.
- Shared transactions buffer output and commit only below `rollback_status`; SSE/streaming handlers cannot escape the transaction boundary.
- Commit and push coherent milestones to `feature/reactive-sql-v2`; never claim an acceptance scenario passed without running it.

## Review focus

- SQL placeholder-looking text inside every literal/comment style remains unchanged while bind names rewrite safely.
- Missing, explicit null, false, zero, and empty string remain distinguishable across source and model validation.
- Parallel requests with separate transaction/input/result contexts cannot see each other's state.
- Cache invalidation racing with a pending fill cannot reinsert stale data.
- Caddy error handlers run after rollback and do not receive a partially written response.

## Tasks

1. **Database adapters and named app config:** typed database definitions, PG/SQLite open/ping/close, capability validation, pool defaults, secure SQLite options, integration tests against both drivers.
2. **Models and input sources:** model field schemas and defaults/constraints, reusable source resolver, one-time bounded JSON body parsing, typed SQL argument conversion, SQL lexer and safe named bind rewriting.
3. **SQL query, Caddy result variables, and JSON response:** named results, row/scalar/rows/none contracts, model validation, Caddy placeholders/CEL scalars, `sql_json` field mapping and statuses.
4. **Caddy transaction wrapper:** parse nested standard route/handle blocks, buffer up to 4 MiB, rollback on errors/status/cancellation, commit before releasing response, reject streaming, and collect invalidations.
5. **Resources and parameterized SSE:** typed single/composite resource keys, path-regexp placeholders, targeted/all invalidation, private/shared grouping, reload/lifecycle behavior, integration tests.
6. **Endpoint cache:** bounded LRU store, typed keys/access-key isolation, TTL, strong ETag/304, Cache-Control, generation-safe fill and invalidation.
7. **Caddyfile/JSON verification, examples, compatibility docs, and CI:** adapt/validate both formats, live PostgreSQL and SQLite smoke tests, race suite, xcaddy build, final security and contract review.
