---
name: reactive-sql-gateway
description: Build and verify Caddy systems that use the Reactive SQL Gateway plugin with PostgreSQL or SQLite.
license: MIT
---

# Reactive SQL Gateway

Use this skill when creating or changing a Caddy configuration that uses the Reactive SQL Gateway plugin. It covers the currently tested plugin behavior and keeps HTTP routing and response handling in Caddy.

## Workflow

1. Inspect the project's Caddy version, plugin release pin, existing Caddyfile, database schema, authentication middleware, and deployment environment. Read [the verified configuration guide](references/operations.md) and the matching [PostgreSQL](references/examples/postgres/Caddyfile) or [SQLite](references/examples/sqlite/Caddyfile) example.
2. Confirm any missing application decisions with the project owner: routes, request/response fields, database choice, identity source, and authorization policy. The plugin does not provide authentication or authorization; rely on configured Caddy middleware and database permissions.
3. Configure named database connections and validated models in `reactive_sql`. Use `sql_input` to map request data into typed model fields and `sql_query` with named binds for every value. Keep SQL statements and SQL files administrator-controlled.
4. Use Caddy matchers and `route`/`handle`/CEL for routing and branching. Let `respond`, `header`, and `handle_errors` shape HTTP responses from `{http.vars.sql.<name>.json}` and safe SQL error placeholders.
5. Add `sql_transaction`, `sql_sse`, or `sql_cache` only when their database-specific behavior is needed. Keep Caddy in charge of HTTP status, headers, liveness, access logs, and the metrics endpoint.
6. Validate the adapted Caddyfiles and run the project's tests. In this repository, use `make validate` and `make test`; in another project, use its equivalent Caddy build, validation, and integration checks.

## Safety rules

- Always bind data values as typed named SQL parameters. Never interpolate request values into SQL text.
- Dynamic SQL identifiers must use a closed administrator-defined allowlist and an identifier marker.
- Source DSNs and credentials from the deployment's secret mechanism. Do not put credentials in examples or generated responses.
- Make cache privacy explicit. Use a trusted `access_key` for per-user data or `public true` only for data safe to share.
- Keep SSE resource keys and cache invalidation aligned with the SQL mutations that change those resources.

Read `references/operations.md` for directive behavior, failure cases, and detailed examples. In a released ZIP, `references/release-pin.md` records the exact plugin and Caddy versions; the source-tree copy is a template.
