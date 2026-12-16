# Reactive SQL Gateway for Caddy

Reactive SQL Gateway adds typed SQL execution, transaction, resource invalidation, SSE, a SQL-aware local cache, and database readiness checks to Caddy. Caddy keeps ownership of HTTP routes, matchers, CEL conditions, status codes, headers, response bodies, error routes, access logs, and the Prometheus endpoint.

The plugin supports named PostgreSQL and SQLite connections through one adapter boundary. Request values are always bound as SQL parameters. SQL identifiers can vary only through an explicit allowlist. There is no built-in authentication or authorization; configure those with Caddy middleware before the SQL handlers.

## Requirements

- Go 1.25 or newer
- Caddy 2.10.2
- Docker Compose for the PostgreSQL integration tests
- `xcaddy` for building a host-native Caddy binary with `make build`
- `sqlite3` for loading the optional SQLite example schema

## Code layout

- `caddy/` is the public plugin entry point. Its root only registers modules and re-exports their public Caddy types.
- `caddy/app/` owns database lifecycle and readiness.
- `caddy/configfile/` parses the global `reactive_sql` block and SQL handler directives.
- `caddy/handlers/` contains SQL middleware and route validation as one package because they share request and transaction state.
- `caddy/runtime/` defines the contracts shared by the app and handlers.
- `internal/` contains reusable database, model, execution, cache, registry, and metrics packages.
- `tests/` contains every Go test.

`README.md`, `SPEC.md`, and `examples/` stay at the module root. The root contains no Go source files.

## Run with PostgreSQL

```sh
make dev
```

`make dev` builds the plugin into a Linux Caddy container, starts PostgreSQL, and serves the full [PostgreSQL example](examples/Caddyfile) at `http://127.0.0.1:8080`. PostgreSQL loads `examples/schema.postgres.sql` into the named `postgres_data` volume the first time that volume is initialized.

```sh
curl -i http://127.0.0.1:8080/health/live
curl -i http://127.0.0.1:8080/health/ready
make logs
make down
```

`make down` stops and removes the containers while preserving the database volume. The PostgreSQL example exposes `/health/live`, `/health/ready`, `POST /api/projects`, `GET /api/projects/{id}`, `GET /api/projects/{id}/stream`, and `/metrics`. The create route expects an upstream authentication handler to set `{http.auth.user.id}`.

To build and run a host-native Caddy binary instead of the containerized Caddy service:

```sh
go install github.com/caddyserver/xcaddy/cmd/xcaddy@v0.4.7
make build
docker compose up -d --wait postgres
export DATABASE_URL='postgres://postgres:reactive-sql-test@127.0.0.1:54329/reactive_sql_test?sslmode=disable'
./bin/caddy run --config examples/Caddyfile --adapter caddyfile
```

## Run with SQLite

```sh
mkdir -p /tmp/reactive-sql
sqlite3 /tmp/reactive-sql/projects.db < examples/schema.sqlite.sql
export SQLITE_DSN='file:/tmp/reactive-sql/projects.db'
./bin/caddy run --config examples/Caddyfile.sqlite --adapter caddyfile
```

Both examples use the same result models and SQL statements. The schema files contain the small driver-specific difference needed for generated integer IDs.

## Configuration model

Declare named databases, data models, resources, and cache stores in the global `reactive_sql` block. HTTP handlers reference those names. See the complete [PostgreSQL Caddyfile](examples/Caddyfile) and [SQLite Caddyfile](examples/Caddyfile.sqlite).

```caddyfile
{
    reactive_sql {
        database primary {
            driver postgres
            dsn {$DATABASE_URL}
        }
        model project {
            field id int64 { required }
            field title text { required }
        }
        resource project {
            key id int64
        }
    }
}
```

`sql_input` validates and names values from the body, query string, headers, cookies, Caddy placeholders, literals, earlier inputs, or earlier SQL results. A model field defines its type, required/null behavior, defaults, and constraints.

```caddyfile
sql_input create_input {
    model project_create
    bind title body.project.title
    bind page query.page
}
```

`sql_query` accepts one static statement or an administrator-selected SQL file. Named `:bind` values are converted to driver parameters; positional parameters and request interpolation in SQL are rejected. A query publishes a canonical result at `{http.vars.sql.<name>.json}` plus row count, success state, and explicitly exposed CEL fields. Use Caddy `respond`, `header`, `route`, `handle`, matchers, and CEL to shape and branch on results.

```caddyfile
sql_query lookup {
    database primary
    query "SELECT id, title FROM projects WHERE id = :id"
    bind id query.id int64
    result row
    model project_row
    expose id
}

@found expression `{http.vars.sql.lookup.row_count} > 0`
handle @found {
    header Content-Type application/json
    respond "{http.vars.sql.lookup.json}"
}
```

For dynamic table or column names, declare a closed allowlist and use a SQL identifier marker. Each allowlisted identifier segment is quoted; arbitrary request text never becomes SQL syntax.

```caddyfile
sql_query list {
    database primary
    query "SELECT id, title FROM {{identifier:table}} ORDER BY id"
    identifier table query.table projects archived_projects
    result rows
    model project_row
}
```

## Transactions and errors

`sql_transaction` starts a single-database transaction around an ordinary Caddy `route`. SQL results are available to later handlers in that route. Caddy responses are buffered until commit. Handler errors, request cancellation, response limits, and statuses at or above `rollback_status` cause rollback. The default threshold is 400. SQL-triggered errors use normal Caddy `handle_errors`; the plugin publishes safe `{http.vars.sql.error.code}` and `{http.vars.sql.error.request_id}` values and does not format an error body.

An individual `sql_query` outside a transaction commits its short transaction before it invokes the next handler. A later Caddy error cannot roll back that committed query. Unknown commit outcomes are never retried and trigger conservative resource invalidation.

## Background SQL jobs

Declare jobs in the global block. Each job runs static SQL in a transaction and
invalidates the resource keys returned by the statement after commit.

```caddyfile
job game_timeouts {
    database primary
    interval 5s
    timeout 4s
    query "SELECT game_id AS id FROM process_due_timeouts()"
    invalidate game id
}
```

`invalidate game id` maps resource key `id` to result column `id`. For a
composite key or a different column name, use a block.

```caddyfile
invalidate game {
    key tenant_id tenant_id
    key id game_id
}
```

A job can declare multiple distinct resources. Return exactly the mapped
columns, with non-null values convertible to their declared resource types.
The same configuration is available in JSON under `apps.reactive_sql.jobs`.

```json
{
  "jobs": {
    "game_timeouts": {
      "database": "primary",
      "interval": "5s",
      "timeout": "4s",
      "query": "SELECT game_id AS id FROM process_due_timeouts()",
      "invalidate": [{"resource": "game", "keys": {"id": "id"}}]
    }
  }
}
```

The first run occurs after the interval. Each subsequent interval starts after
the previous run completes. The default timeout is 5 seconds. Failed runs
are retried on the next interval. An uncertain commit invalidates all keys of
the configured resources and suspends the job until reload. Check the database
before resuming it.

Background invalidation covers all hosts for the configured database and
resource in this Caddy process. Private SSE subscriptions remain separate.
Multiple Caddy instances need database-level coordination for the SQL and an
external event delivery mechanism to refresh other instances' SSE and caches.
Each instance otherwise runs its own jobs.

### PostgreSQL example

See [Caddyfile.jobs](examples/Caddyfile.jobs) and
[schema.jobs.postgres.sql](examples/schema.jobs.postgres.sql). Load the schema
into a disposable PostgreSQL database, set `DATABASE_URL`, then run

```sh
./bin/caddy run --config examples/Caddyfile.jobs --adapter caddyfile
curl -N http://localhost:8080/games/1/stream
```

The example locks up to 100 due rows with `FOR UPDATE SKIP LOCKED`, updates
them, and returns their IDs. The connected stream receives the committed
snapshot when its game expires.

### Migrating an external scheduler

1. Move the scheduler's SQL into a job and map its returned IDs.
2. Verify transaction behavior, locking, timeouts, SSE, and cache invalidation
   against a test database.
3. Stop the external scheduler before enabling the Caddy job. Monitor job
   errors and last success after reload.
4. Remove the old scheduler container and internal HTTP trigger once verified.

### Edin Game SQL example

Assuming a table `games` with `id`, `status`, and `turn_deadline_at`,
and a database-local, volatile `api_process_game_timeouts(bigint)` function
that returns 1 only when it changes the game, use this statement with a
5-second interval.

```sql
WITH due AS MATERIALIZED (
    SELECT g.id
    FROM games AS g
    WHERE g.status = 'active'
      AND g.turn_deadline_at <= CURRENT_TIMESTAMP
    ORDER BY g.id
    LIMIT 100
    FOR UPDATE OF g SKIP LOCKED
), processed AS MATERIALIZED (
    SELECT id, api_process_game_timeouts(id) AS changed
    FROM due
)
SELECT id FROM processed WHERE changed = 1;
```

Adapt the table, status and deadline predicates to the actual schema. The
materialized result evaluates the function once per selected game. The row
locks coordinate concurrent workers while the transaction is open. Verify
that the function uses compatible locking and that any external side effects
are independently idempotent. After migration, the application can remove
`game-turn-scheduler` and `POST /internal/game-timeouts/{id}`.

## SSE and resources

`sql_sse` uses Caddy matchers such as `path_regexp`; capture placeholders like `{http.regexp.project_stream.1}` can supply resource keys and SQL binds. Every connection gets a full JSON snapshot. `private` scope is the default; `shared` scope only groups clients whose typed resource key and SQL inputs match. A committed query declaring `invalidate` refreshes only the matching resource groups. SSE is process-local, uses short read transactions, and sends a fresh snapshot after reconnect.

Defaults are a 30-second heartbeat, 100-millisecond debounce, 1,000 subscribers and 500 groups per endpoint, a 10-second write timeout, and a five-minute connection lifetime. Refresh concurrency is bounded by the local worker limit. Slow clients are disconnected; refresh errors send a generic SSE error event and retry with backoff.

## SQL-aware cache

`sql_cache` is an opt-in, process-local cache for successful GET/HEAD responses from a nested Caddy route. It supports TTL, LRU capacity bounds, ETag/304, and resource-key invalidation. It bypasses requests with bodies and does not cache errors, non-200 responses, `Set-Cookie`, or streaming responses.

Personal caches require an `access_key` from trusted middleware; public caches must explicitly set `public true`. Include every request value that changes the response in `key` directives. Caddy `header` configures `Cache-Control` and other HTTP headers. SQLite and PostgreSQL use the same cache behavior; each Caddy process has its own entries.

## Readiness, metrics, and JSON configuration

Use Caddy `respond 204` for liveness. `sql_health { check readiness }` pings all configured databases or the names explicitly listed with `database <name>`, then passes control to the next Caddy handler. Put Caddy's `metrics` handler on the desired route (the examples use `/metrics`); the plugin registers only SQL, database, SSE, and cache metrics in Caddy's registry. Use Caddy's `log` for HTTP access logs.

Every module has a JSON representation. Generate the canonical JSON for the installed Caddy version with:

```sh
./bin/caddy adapt --config examples/Caddyfile --adapter caddyfile --pretty
```

The resulting `apps.reactive_sql` object contains named databases, models, resources, cache stores, and jobs. HTTP modules use IDs `http.handlers.sql_input`, `http.handlers.sql_query`, `http.handlers.sql_transaction`, `http.handlers.sql_sse`, `http.handlers.sql_cache`, and `http.handlers.sql_health`. `caddy validate` provisions and validates the adapted JSON without starting the Caddy servers.

## AI agent skill

This repository includes a portable [Agent Skill](skills/reactive-sql-gateway/SKILL.md) for building Caddy systems with the plugin. It teaches agents to use the verified PostgreSQL and SQLite configurations, bind SQL values safely, and rely on Caddy for HTTP routing and responses.

Each successful push to `main` publishes a version-matched Skill ZIP alongside the Linux Caddy binaries in the [GitHub Releases](https://github.com/docup1/caddy-reactive-sql/releases) page. Choose the release for the plugin commit you deploy, download `reactive-sql-gateway-skill_sha-<full-commit-SHA>.zip`, and verify it with that release's `SHA256SUMS`. Extract the `reactive-sql-gateway` folder into the skill directory supported by your AI agent. The archive's `references/release-pin.md` records the exact plugin commit, Caddy version, and Go module version.

To validate Skill changes locally, install the pinned Agent Skills validator and run `make skill-test`:

```sh
python3 -m venv .venv-skills
. .venv-skills/bin/activate
python -m pip install "git+https://github.com/agentskills/agentskills.git@83021e2be457a9b6679148719c1f6074f0ad975e#subdirectory=skills-ref"
make skill-test
```

`make test` runs the Skill checks together with the Go tests, vet, and PostgreSQL Caddy smoke test before a release can be published.

## Verification

All Go test files are kept under the top-level `tests/` directory. The
`tests/reactivesql/` suite provisions the plugin through Caddy's public module
lifecycle; package-level tests live under matching `tests/internal/` paths.

```sh
make test
make validate
```

`make test` builds and starts the root Compose stack, runs the Go suite with PostgreSQL integration coverage, runs `go vet`, and smoke-tests Caddy liveness, readiness, and a real SQL lookup through the full PostgreSQL example. It always stops the containers afterward and keeps the named database volume. `make validate` uses `xcaddy` to build `bin/caddy`, then adapts and validates both example Caddyfiles. Host ports can be changed with `POSTGRES_PORT` and `CADDY_PORT`, for example `make test CADDY_PORT=18080`.

SQLite unit and handler integration tests run without Docker. PostgreSQL adapter and result integration tests use `TEST_DATABASE_URL` and skip when it is unset.

## CI and releases

GitHub Actions runs formatting checks, Agent Skill validation, and `make test` on pushes and pull requests. Every push to `main` publishes a release after that test job succeeds. Each release is tagged `sha-<full commit SHA>` and includes Caddy binaries built with this plugin for Linux amd64 and arm64, the matching Agent Skill ZIP, build information, and `SHA256SUMS` covering every downloadable archive.
