# Configuration and operations

This guide describes behavior verified by the repository's implementation, examples, and tests. When working in another checkout, inspect its source and examples before relying on a detail here.

## Caddy owns the HTTP flow

Use the plugin for SQL-specific work: named connections, model validation, bound query execution, transactions, SSE snapshots and resource invalidation, SQL-aware local caching, readiness checks, and SQL/database/SSE/cache metrics. Use Caddy's `route`, `handle`, matchers, CEL, `respond`, `header`, `handle_errors`, `metrics`, and `log` for the HTTP flow.

The canonical JSON result for `sql_query result` named `lookup` is `{http.vars.sql.lookup.json}`. The handler also publishes row count and explicitly exposed CEL fields. Use those values in later Caddy handlers to branch and format responses. SQL errors become Caddy HTTP errors; `handle_errors` can read the safe `{http.vars.sql.error.code}` and `{http.vars.sql.error.request_id}` placeholders.

## Models, request inputs, and SQL

- Declare models under the global `reactive_sql` block. `sql_input` maps fields from JSON body paths, query parameters, headers, cookies, Caddy placeholders, literals, earlier inputs, or earlier query results.
- Bind every SQL value by name. `sql_query` converts named binds to the selected driver's parameters; request text is never concatenated into SQL.
- Keep query text or selected SQL file paths static and administrator-controlled. Request placeholders are not allowed in SQL text or file paths.
- Dynamic table or column names require a SQL identifier marker and a closed allowlist in the configuration. For example, `identifier table query.table projects archived_projects` can safely select only between those two tables when SQL uses `{{identifier:table}}`. Keep ordinary values such as IDs in named `bind` parameters.
- A model validates types, required values, and configured constraints before query execution. Do not skip model validation for request-derived values.

## Transactions and results

`sql_transaction` wraps an ordinary Caddy `route` for one database. Run `sql_input` before the transaction, then issue queries and use their results later in the route. The transaction buffers the response until commit. Handler errors, cancellation, response limits, and HTTP statuses at or above `rollback_status` roll back. The default rollback threshold is 400.

A standalone `sql_query` commits its short transaction before the next handler runs. A later Caddy error cannot undo that committed query. Do not enable query retries inside an explicit `sql_transaction`.

## SSE and cache

Use Caddy `path_regexp` matchers to identify independent SSE routes and extract resource keys. `sql_sse` defaults to private client groups; shared scope is only appropriate when the typed resource key and SQL inputs are identical and the data is safe to share. A committed query's `invalidate` declaration refreshes matching resource groups. SSE is process-local and sends a fresh snapshot after reconnect.

`sql_cache` is an opt-in process-local cache around a Caddy route. It supports TTL, bounded capacity, ETag/304, and resource invalidation. It only caches successful GET/HEAD responses that meet its response constraints. Choose either a trusted `access_key` for private data or `public true` for data that is genuinely public. Set `Cache-Control` with Caddy's `header` when clients or intermediaries should cache the response.

## Readiness, security, and validation

- Use Caddy `respond 204` for liveness. `sql_health` checks readiness of configured databases and then passes control to the next handler.
- Authentication and authorization belong in configured Caddy middleware or another trusted layer before SQL handlers. The plugin has no built-in authentication.
- Use least-privilege database credentials. Do not expose SQL, bind values, DSNs, or stack traces in responses or logs.
- Run `make validate` to adapt and validate the PostgreSQL and SQLite examples, then `make test` for Go tests, vet, the PostgreSQL Caddy smoke test, and Agent Skill/package checks.

## Portable examples

- [PostgreSQL Caddyfile](examples/postgres/Caddyfile) and [schema](examples/postgres/schema.sql)
- [SQLite Caddyfile](examples/sqlite/Caddyfile) and [schema](examples/sqlite/schema.sql)

These are copies of the repository's root `examples/` files. The skill test compares them byte-for-byte to catch drift.
