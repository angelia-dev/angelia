#!/usr/bin/env bash
# Checks that the vendored spec files are byte-identical to the spec release
# named in api/SPEC_VERSION (spec proposal 0002, Q11). Needs git and network
# access to github.com. SPEC_REPO overrides the repository (a URL or an absolute path).
set -euo pipefail

cd "$(dirname "$0")/.."

repo="${SPEC_REPO:-https://github.com/angelia-dev/spec}"
version="$(cat api/SPEC_VERSION)"
if [[ ! "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?$ ]]; then
  echo "check-vendored-spec: api/SPEC_VERSION is not a release tag (vX.Y.Z): $version" >&2
  exit 1
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
# Fetch the tag by its full name: `clone --branch` would prefer a branch called
# like the tag, which is not a release.
git init --quiet "$tmp/spec"
git -C "$tmp/spec" fetch --quiet --depth 1 "$repo" "refs/tags/$version"
git -C "$tmp/spec" -c advice.detachedHead=false checkout --quiet FETCH_HEAD

# <path here>:<path in the spec repository>, a file or a whole directory.
pairs=(
  api/openapi/angelia.v1.yaml:openapi/angelia.v1.yaml
  api/schemas/release:schemas/release
  api/mcp/tools.v1.json:mcp/tools.v1.json
  internal/event/testdata/spec/schemas/release:schemas/release
  internal/event/testdata/spec/examples/valid/release:examples/valid/release
  internal/event/testdata/spec/examples/invalid/release:examples/invalid/release
  internal/sink/webhook/testdata/angelia-vectors/vectors.json:webhooks/v1/vectors.json
)
status=0
for pair in "${pairs[@]}"; do
  if ! diff -r "${pair%%:*}" "$tmp/spec/${pair#*:}"; then
    echo "check-vendored-spec: ${pair%%:*} differs from spec $version" >&2
    status=1
  fi
done
if [[ $status -eq 0 ]]; then
  echo "check-vendored-spec: ${#pairs[@]} paths match spec $version"
fi
exit $status
