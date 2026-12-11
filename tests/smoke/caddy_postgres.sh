#!/bin/sh
set -eu

repo_root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
cd "$repo_root"

services=$(docker compose config --services)
printf '%s\n' "$services" | grep -Fxq caddy || {
	echo "Compose does not define the Caddy test service" >&2
	exit 1
}
printf '%s\n' "$services" | grep -Fxq postgres || {
	echo "Compose does not define the PostgreSQL test service" >&2
	exit 1
}

base_url=${CADDY_BASE_URL:-http://127.0.0.1:8080}
attempt=0
until curl --fail --silent --output /dev/null "$base_url/health/live"; do
	attempt=$((attempt + 1))
	if [ "$attempt" -ge 30 ]; then
		echo "Caddy did not become live at $base_url" >&2
		exit 1
	fi
	sleep 1
done

curl --fail --silent --show-error --output /dev/null "$base_url/health/ready"

response_file=$(mktemp)
trap 'rm -f "$response_file"' EXIT HUP INT TERM
status=$(curl --silent --show-error --output "$response_file" --write-out '%{http_code}' \
	"$base_url/api/projects/9223372036854775807")
if [ "$status" != 404 ]; then
	echo "Expected the full PostgreSQL example to return 404 for a missing row; got $status" >&2
	cat "$response_file" >&2
	exit 1
fi
grep -Fq '"code":"not_found"' "$response_file" || {
	echo "Expected the SQL handler's not_found error code in the response" >&2
	cat "$response_file" >&2
	exit 1
}

echo "Caddy PostgreSQL smoke test passed (liveness, readiness, SQL lookup)"
