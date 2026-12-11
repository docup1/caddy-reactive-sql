#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
version="${VERSION:?VERSION is required}"
module_version="${MODULE_VERSION:?MODULE_VERSION is required}"
caddy_version="${CADDY_VERSION:-2.10.2}"

if ! [[ "$version" =~ ^sha-[0-9a-f]{40}$ ]]; then
	echo "VERSION must be sha-<full 40-character commit SHA>" >&2
	exit 1
fi
if ! [[ "$module_version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$ ]]; then
	echo "MODULE_VERSION must be a canonical Go module version" >&2
	exit 1
fi

commit="${version#sha-}"
stage="$repo_root/dist/skill-package"
skill_dir="$stage/reactive-sql-gateway"
archive="$repo_root/dist/reactive-sql-gateway-skill_${version}.zip"

rm -rf "$stage"
rm -f "$archive"
mkdir -p "$skill_dir"
cp -R "$repo_root/skills/reactive-sql-gateway/." "$skill_dir/"
cp "$repo_root/LICENSE" "$skill_dir/LICENSE"

cat > "$skill_dir/references/release-pin.md" <<EOF
# Release pin

release: $version
commit: $commit
caddy_version: v$caddy_version
module: github.com/docup1/caddy-reactive-sql
module_version: $module_version
build: xcaddy build v$caddy_version --with github.com/docup1/caddy-reactive-sql/caddy@$module_version
EOF

mkdir -p "$repo_root/dist"
(cd "$stage" && zip -rq -X "$archive" reactive-sql-gateway)
echo "Created $archive"
