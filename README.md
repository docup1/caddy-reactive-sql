# Reactive SQL Gateway for Caddy

A Caddy 2 module that runs administrator-defined PostgreSQL statements as HTTP handlers and sends full SSE snapshots after committed mutations. Caddy provides routing; PostgreSQL holds application data and business logic. This module does not implement authentication or authorization.

## Build and run the example

Requirements: Go 1.25 or newer, Caddy 2, Docker Compose, and PostgreSQL 17 or newer.

```sh
docker compose up -d --wait
export DATABASE_URL='postgres://postgres:reactive-sql-test@127.0.0.1:54329/reactive_sql_test?sslmode=disable'
go run ./examples/migrate
go install github.com/caddyserver/xcaddy/cmd/xcaddy@latest
xcaddy build v2.10.2 --with github.com/docup1/caddy-reactive-sql=.
./caddy run --config examples/Caddyfile --adapter caddyfile
```

The example exposes `POST /api/counter`, `GET /api/counter`, `GET /api/counter/stream`, `/health/ready`, `/health/live`, and `/metrics`. Each successful increment commits in PostgreSQL before the SSE endpoint recomputes and broadcasts its complete snapshot.

## Configuration

The `postgres` global option configures one pool for the Caddy process. `sql` and `sql_sse` are HTTP handler directives; their JSON module IDs are `http.handlers.sql` and `http.handlers.sql_sse`.

```caddyfile
{
    postgres {
        dsn {$DATABASE_URL}
        max_connections 30
        min_connections 2
        connect_timeout 5s
    }
}

:8080 {
    route {
        @create {
            method POST
            path /api/items
        }
        handle @create {
            sql {
                query "SELECT api.create_item($1, $2)"
                param {http.auth.user.id} uuid
                param body.name text
                result scalar
                status 201
                trigger /api/items/stream
            }
        }

        @stream {
            method GET
            path /api/items/stream
        }
        handle @stream {
            sql_sse {
                query "SELECT * FROM api.get_items() ORDER BY id"
                scope shared
                heartbeat 30s
                debounce 100ms
            }
        }
    }
}
```

Use Caddy's normal matchers and middleware to protect routes before `sql` or `sql_sse`. Every `param` is passed as a typed PostgreSQL parameter; request data is never interpolated into SQL. Private SSE groups are isolated per connection by default. `shared` groups require identical parameter values. Configure SSE routes with static exact paths so triggers can be checked during Caddy startup.

The Caddyfile adapter produces the equivalent JSON app and HTTP handler modules. Their IDs are `reactive_sql`, `http.handlers.sql`, `http.handlers.sql_sse`, and `http.handlers.sql_health`. `caddy adapt` followed by `caddy validate` checks the JSON form.

## Parameters and SQL results

Each `param` adds one positional argument to the configured SQL statement, in declaration order. Supported sources are `{placeholder}`, `body.<key>`, `query.<key>`, `header.<name>`, `cookie.<name>`, and `literal.<value>`. Supported PostgreSQL types are `text`, `bool`, `int64`, `numeric`, `uuid`, `jsonb`, and `timestamptz`. Add `optional` to pass SQL NULL when a source is absent. Required missing values, invalid JSON, duplicate query values, and invalid typed values return 400. JSON request bodies are limited to 1 MiB; larger bodies return 413.

`result` accepts `rows` (the default), `row`, `scalar`, or `none`. `rows` always returns an array; `row` requires exactly one row and returns 404 if none exists; `scalar` requires exactly one row and column; `none` returns no body and defaults to 204. For `none`, set `status` explicitly if another success status is needed. Integer `int8` and `numeric` results are strings to preserve precision, UUIDs and timestamps are strings, JSONB stays native JSON, and SQL NULL stays `null`. Duplicate result column names are rejected. Responses are limited to 10,000 rows and 4 MiB; an over-limit result rolls back before commit.

Queries must contain one SQL statement. The plugin rejects transaction/session control, session-scoped advisory locks, temporary tables, and `set_config`. Put multi-step business operations in PostgreSQL functions. Each HTTP call, including reads, runs in its own transaction. `transaction` supports `isolation` (`read_committed`, `repeatable_read`, or `serializable`), `read_only`, `timeout` (5s by default), and `retries` (0 by default, maximum 5). Only serialization failures and deadlocks retry the whole transaction. An unknown COMMIT outcome returns 503 with `commit_outcome_unknown` and does not retry; configured triggers are conservatively refreshed.

## Reactive SSE behavior

Every accepted SSE connection registers before its initial read and receives a full `snapshot` array. After a successful SQL handler COMMIT, each configured `trigger` marks the target endpoint dirty; the scheduler reruns that endpoint's SQL using the subscription's fixed parameters. It does not send mutation parameters to the subscriber. Triggers must resolve to one unique exact SSE path in the same site, and startup rejects missing or ambiguous targets.

`scope private` is the default and creates an isolated refresh group per connection. Explicit `scope shared` groups clients with identical typed parameters and broadcasts one snapshot to that group. Use shared only when all clients are meant to see the same query result. `distinct` defaults to true, so an unchanged canonical JSON snapshot is not resent. The first snapshot is always sent. Clients replace local state on each snapshot; reconnect opens a new query and gets a current snapshot. Event IDs and replay are not provided.

SSE defaults are a 30s heartbeat, 100ms debounce, 1,000 subscribers and 500 refresh groups per endpoint, a 10s write timeout, and a 5m maximum connection lifetime. Refresh concurrency defaults to 8 and is bounded by the PostgreSQL pool. Slow clients keep only their newest pending snapshot; write timeouts close them. Refresh failures send a generic `error` event, keep the last successful snapshot, and retry with backoff. Permission errors close the affected subscription. `Cache-Control: no-transform` and `X-Accel-Buffering: no` are set for streaming responses.

## Errors and operations

Errors use `{"error":{"code":"...","message":"...","request_id":"..."}}`; PostgreSQL text, SQL, parameters, DSNs, and stack traces are not returned. Common statuses are 400 for invalid parameters, 403 for SQLSTATE 42501, 404 for a missing `row`, 409 for uniqueness or exhausted serialization retries, 422 for other integrity constraints, 429 for endpoint limits, 503 for database failures or unknown COMMIT, and 504 for timeouts.

`sql_health` supports `check readiness` (a database ping) and `check liveness` (process state). Caddy's `metrics` handler exposes bounded-label module metrics for HTTP requests/errors/latency, pool usage and waits, transaction retries, active SSE clients/groups, refreshes/errors/duration, coalesced triggers, and slow-client disconnects. Structured SQL request logs include request ID, endpoint, duration, HTTP status, SQLSTATE, and transaction outcome without SQL parameters.

The module does not implement authentication, authorization, credentials, or sessions. External middleware must set any placeholders used by a query; a missing required placeholder returns 400. SSE parameters are captured at connection time and are not revalidated during the stream. Each Caddy process has its own registry, so database writes that bypass configured handlers and writes from other Caddy instances do not trigger refreshes. Delivery is best-effort; clients recover current state by reconnecting.

## Test and verify

```sh
docker compose up -d --wait
TEST_DATABASE_URL="$DATABASE_URL" go test -race ./...
go vet ./...
xcaddy build v2.10.2 --with github.com/docup1/caddy-reactive-sql=.
./caddy adapt --config examples/Caddyfile --adapter caddyfile --pretty
./caddy validate --config examples/Caddyfile --adapter caddyfile
```

PostgreSQL integration tests skip when `TEST_DATABASE_URL` is unset. CI runs unit and integration tests with `-race`, builds Caddy, validates the example, and exercises SQL, SSE, readiness, and metrics over HTTP.

## Scope

The MVP uses a single Caddy process and PostgreSQL instance. It does not provide authorization, sessions, cross-process invalidation, CDC, WebSockets, or guaranteed event delivery. SSE sends complete snapshots; clients replace local state on each `snapshot` event and reconnect for a fresh snapshot.
