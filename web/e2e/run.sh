#!/usr/bin/env bash
# End-to-end tests of the admin UI (#308): a real `angelia serve` with the
# embedded UI, a test-only OpenID Connect provider (internal/e2e/fakeidp) and
# Playwright (web/e2e/*.spec.ts).
#
#   make e2e            # or: web/e2e/run.sh [playwright test arguments]
#
# Needs Go (the version of go.mod), Node 22 and a Chromium for Playwright
# (`npx playwright install chromium` once, from web/). Nothing leaves the
# machine: both servers listen on 127.0.0.1, the database is a temporary
# SQLite file and only the api role runs, so no watch is ever checked.
#
#   E2E_ANGELIA_PORT  port of angelia (default 18080)
#   E2E_IDP_PORT      port of the fake provider (default 18081)
#   E2E_SKIP_BUILD=1  reuse bin/angelia-e2e and bin/fakeidp-e2e from an earlier run
#   E2E_KEEP=DIR      copy both servers' logs into DIR at the end
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "$here/../.." && pwd)"
port="${E2E_ANGELIA_PORT:-18080}"
idp_port="${E2E_IDP_PORT:-18081}"

work="$(mktemp -d)"
pids=()
cleanup() {
	status=$?
	for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
	for pid in "${pids[@]}"; do wait "$pid" 2>/dev/null || true; done
	if ((status != 0)); then
		echo "::group::angelia log"; cat "$work/angelia.log" 2>/dev/null || true; echo "::endgroup::"
		echo "::group::fakeidp log"; cat "$work/fakeidp.log" 2>/dev/null || true; echo "::endgroup::"
		echo "e2e FAILED (exit $status)" >&2
	fi
	[[ -n "${E2E_KEEP:-}" ]] && cp "$work"/*.log "$E2E_KEEP"/ 2>/dev/null; rm -rf "$work"
	exit "$status"
}
trap cleanup EXIT

step() { echo "==> $*"; }

if [[ "${E2E_SKIP_BUILD:-}" != 1 ]]; then
	step "build the UI and angelia with it embedded"
	make -C "$root" web build BINARY=angelia-e2e
	(cd "$root" && CGO_ENABLED=0 go build -o bin/fakeidp-e2e ./internal/e2e/fakeidp)
fi

# Random per run; both servers read it from the environment.
E2E_OIDC_CLIENT_SECRET="$(head -c 24 /dev/urandom | base64 | tr -d '/+=')"
export E2E_OIDC_CLIENT_SECRET

cat >"$work/angelia.yaml" <<YAML
listen: 127.0.0.1:${port}
database:
  dsn: sqlite://${work}/angelia.db
http:
  # Only for the fake provider on loopback; never in production.
  allow_networks: [127.0.0.0/8]
ui:
  enabled: true
  public_url: http://127.0.0.1:${port}
  oidc:
    - name: e2e
      display_name: E2E provider
      issuer: http://127.0.0.1:${idp_port}
      client_id: angelia-e2e
      client_secret_env: E2E_OIDC_CLIENT_SECRET
      allowed_algs: [RS256]
  access:
    - provider: e2e
      subject: e2e-admin
      role: admin
YAML

step "start the fake provider on 127.0.0.1:${idp_port}"
"$root/bin/fakeidp-e2e" -listen "127.0.0.1:${idp_port}" \
	-redirect-uri "http://127.0.0.1:${port}/ui/auth/callback/e2e" >"$work/fakeidp.log" 2>&1 &
pids+=($!)

step "start angelia (api role) on 127.0.0.1:${port}"
ANGELIA_SECRETS_KEY="$(head -c 32 /dev/urandom | base64)" \
	"$root/bin/angelia-e2e" serve --config "$work/angelia.yaml" --roles api >"$work/angelia.log" 2>&1 &
pids+=($!)

wait_up() {
	local url="$1"
	for _ in $(seq 1 100); do
		curl -fsS -o /dev/null "$url" 2>/dev/null && return 0
		for pid in "${pids[@]}"; do kill -0 "$pid" 2>/dev/null || { echo "a server exited early" >&2; return 1; }; done
		sleep 0.2
	done
	echo "timed out waiting for $url" >&2
	return 1
}
wait_up "http://127.0.0.1:${idp_port}/healthz"
wait_up "http://127.0.0.1:${port}/readyz"

step "playwright"
cd "$root/web"
E2E_BASE_URL="http://127.0.0.1:${port}" npx --no-install playwright test --config e2e/playwright.config.ts "$@"
