# Package Layout Refactor Plan

> **For agentic workers:** Execute inline in this session. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Keep Go source out of the repository root, expose the Caddy plugin from `caddy/`, and keep `README.md` and `examples/` at the root.

**Architecture:** Keep `go.mod`, `README.md`, and `examples/` at the repository root. Organize plugin code into `caddy/app`, `caddy/configfile`, `caddy/handlers`, and `caddy/runtime`; keep only the plugin registration and public exports at `caddy/`. Shared database/execution components stay in top-level `internal/`, and all Go tests stay under `tests/`.

**Tech Stack:** Go 1.25, Caddy 2.10.2, xcaddy.

**Spec:** `SPEC.md`, plus the user's accepted layout choices: `caddy/` package, root `tests/`, root `README.md` and `examples/`, one `handlers` package, xcaddy import path update.

## Global Constraints

- The module path remains `github.com/docup1/caddy-reactive-sql`.
- Plugin implementation remains an importable package, not `package main`.
- Keep `go.mod` and `go.sum` at repository root.
- Keep all Go tests under the top-level `tests/` directory.
- Leave no `.go` files at repository root.
- Keep `caddy/handlers` as one package because its directives share transaction and request state.

## Ruling

- Ruling: Keep route-context validation in `caddy/handlers` — it needs prepared query and cache state that belongs to handlers; this avoids exporting internal state only for cross-package access. Cost if wrong: route-context validation stays with handlers instead of the app lifecycle package.

## Review Focus

- Caddy module registration still occurs when xcaddy imports `/caddy` — covered by the Caddy lifecycle and Caddyfile tests.
- Tests can still import root `internal/` packages — covered by `go list ./...` and the test suite.
- Caddyfile test fixtures resolve from root `examples/` while tests run under `tests/reactivesql/` — covered by the example adapt/validate test.
- The generated Caddy binary no longer collides with the source `caddy/` directory — covered by documented `bin/caddy` output path.
- xcaddy resolves the subpackage through a root-module local replacement — documented with the exact command and checked if xcaddy is available.

---

### Task 1: Split Caddy integration packages

**Files:**
- Move: Caddy app lifecycle to `caddy/app/`, Caddyfile parsing to `caddy/configfile/`, HTTP handler code to `caddy/handlers/`, and shared Caddy contracts/state to `caddy/runtime/`.
- Keep: only module registration and public aliases in `caddy/`.
- Modify: `tests/reactivesql/api_aliases_test.go` to import `github.com/docup1/caddy-reactive-sql/caddy`.
- Test: existing `tests/reactivesql/` Caddy lifecycle and handler tests.

- [x] Update the test import first and run the test package to confirm the new package path fails before implementation.
- [x] Move the plugin files into the selected packages and keep cross-package dependencies acyclic through `caddy/runtime`.
- [x] Run `go list ./...` and the Caddy plugin tests.

### Task 2: Update Caddy docs and example paths

**Files:**
- Keep: `README.md` and `examples/` in the repository root.
- Modify: `.gitignore`, README build output and xcaddy import path, `tests/reactivesql/caddyfile_test.go`.

- [x] Keep fixture paths rooted at `../../examples/` and update build commands and docs for the new package layout.
- [x] Build to `bin/caddy` so the executable path does not clash with `caddy/`.
- [x] Run the example Caddyfile adapt/validate test.

### Task 3: Verify and publish the refactor

**Files:** all files changed above.

- [x] Confirm no root-level `.go` files remain and no stale `examples/` or old xcaddy import references remain.
- [x] Run formatting, package listing, test suite, vet, and `git diff --check` as available.
- [x] Review the complete diff, commit on the current feature branch, and push to `origin`.

Final review: self-review (no subagent tool; subagent delegation is disabled in this session).
