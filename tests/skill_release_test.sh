#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
version="${1:-sha-$(git -C "$repo_root" rev-parse HEAD)}"
caddy_version="${CADDY_VERSION:-2.10.2}"
module_version="${2:-v0.0.0-20260101000000-0123456789ab}"

if ! printf '%s\n' "$version" | grep -Eq '^sha-[0-9a-f]{40}$'; then
	echo "expected VERSION=sha-<40 lowercase hex chars>, got: $version" >&2
	exit 1
fi

commit="${version#sha-}"
archive="$repo_root/dist/reactive-sql-gateway-skill_${version}.zip"
temp_dir="$(mktemp -d)"
trap 'rm -rf "$temp_dir"' EXIT

if make -C "$repo_root" skill-package VERSION=sha-invalid MODULE_VERSION="$module_version" CADDY_VERSION="$caddy_version" >"$temp_dir/invalid-version.log" 2>&1; then
	echo "skill-package accepted an invalid release hash" >&2
	exit 1
fi
grep -Fq 'VERSION must be sha-<full 40-character commit SHA>' "$temp_dir/invalid-version.log"

make -C "$repo_root" skill-package VERSION="$version" CADDY_VERSION="$caddy_version" MODULE_VERSION="$module_version"

[[ -f "$archive" ]] || { echo "missing skill archive: $archive" >&2; exit 1; }
unzip -tq "$archive"

top_level="$(unzip -Z1 "$archive" | awk -F/ 'NF { print $1 }' | sort -u)"
[[ "$top_level" == "reactive-sql-gateway" ]] || {
	echo "archive must contain one top-level directory, got: $top_level" >&2
	exit 1
}

unzip -q "$archive" -d "$temp_dir"
skill_dir="$temp_dir/reactive-sql-gateway"
pin_file="$skill_dir/references/release-pin.md"

for path in \
	SKILL.md \
	LICENSE \
	references/operations.md \
	references/release-pin.md \
	references/examples/postgres/Caddyfile \
	references/examples/postgres/schema.sql \
	references/examples/sqlite/Caddyfile \
	references/examples/sqlite/schema.sql; do
	[[ -f "$skill_dir/$path" ]] || { echo "archive is missing $path" >&2; exit 1; }
done

grep -Fxq "commit: $commit" "$pin_file"
grep -Fxq "release: $version" "$pin_file"
grep -Fxq "caddy_version: v$caddy_version" "$pin_file"
grep -Fxq "module_version: $module_version" "$pin_file"
grep -Fxq "build: xcaddy build v$caddy_version --with github.com/docup1/caddy-reactive-sql/caddy@$module_version" "$pin_file"

cmp "$repo_root/LICENSE" "$skill_dir/LICENSE"
cmp "$repo_root/examples/Caddyfile" "$skill_dir/references/examples/postgres/Caddyfile"
cmp "$repo_root/examples/schema.postgres.sql" "$skill_dir/references/examples/postgres/schema.sql"
cmp "$repo_root/examples/Caddyfile.sqlite" "$skill_dir/references/examples/sqlite/Caddyfile"
cmp "$repo_root/examples/schema.sqlite.sql" "$skill_dir/references/examples/sqlite/schema.sql"

staged_dir="$repo_root/dist/skill-package/reactive-sql-gateway"
[[ -d "$staged_dir" ]] || { echo "missing staged skill directory: $staged_dir" >&2; exit 1; }
grep -Fxq "commit: $commit" "$staged_dir/references/release-pin.md"

echo "Agent Skill release archive validated: $(basename "$archive")"
