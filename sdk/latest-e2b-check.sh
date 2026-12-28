#!/usr/bin/env bash
# Run both SDKs' unit tests against the NEWEST e2b release that their declared
# ranges allow, resolved from the registries at run time. This is what a customer
# gets from a fresh `pip install anona-compute` or `npm install e2b`.
#
# The regular checks pin e2b 2.61.0 (the oldest supported) and stay that way; this
# is the second run that catches a break from a new e2b release. It needs network
# access and its target moves, so it is not part of the regular checks.
#
# Usage: sdk/latest-e2b-check.sh [all|python|typescript]   (default: all)
# Needs uv, python3 (3.11+), node and pnpm. Uses the uv and pnpm caches; the
# TypeScript copy lives in a temporary directory that is removed on exit.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
which="${1:-all}"
case "$which" in all | python | typescript) ;; *)
  echo "usage: $0 [all|python|typescript]" >&2
  exit 2
  ;;
esac

# newest_pypi NAME: the newest release on PyPI, for information only.
newest_pypi() {
  curl -fsS "https://pypi.org/pypi/$1/json" 2>/dev/null |
    python3 -c 'import json, sys; print(json.load(sys.stdin)["info"]["version"])' 2>/dev/null || echo unknown
}

python_check() {
  cd "$root/sdk/python"
  # The ranges come from pyproject.toml, so this tests what an install resolves to.
  local reqs
  reqs=$(python3 - <<'EOF'
import re, tomllib
p = tomllib.load(open("pyproject.toml", "rb"))["project"]
deps = p["dependencies"] + p["optional-dependencies"]["desktop"] + p["optional-dependencies"]["test"]
for d in deps:
    if re.split(r"[<>=!~ \[;]", d)[0] in ("e2b", "e2b-desktop", "pytest"):
        print(d)
EOF
)
  local args=()
  while IFS= read -r r; do args+=(--with "$r"); done <<<"$reqs"
  echo "== python: newest within $(echo "$reqs" | paste -sd' ')"
  echo "   newest on PyPI: e2b $(newest_pypi e2b), e2b-desktop $(newest_pypi e2b-desktop)"
  # --refresh-package makes uv ask the index again instead of reusing a cached answer.
  uv run --quiet --no-project --refresh-package e2b --refresh-package e2b-desktop "${args[@]}" \
    bash -c 'python -c "from importlib.metadata import version as v; print(\"   testing: e2b\", v(\"e2b\"), \"e2b-desktop\", v(\"e2b-desktop\"))" &&
             python -m pytest -q -p no:cacheprovider'
}

typescript_check() {
  local tmp
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' RETURN
  # A copy, so the committed lockfile and the pinned run are untouched. The layout
  # is kept because tsconfig.json extends ../../tsconfig.base.json, and the tests read
  # the cases shared with the Python SDK and the CLI from sdk/testdata.
  mkdir -p "$tmp/sdk"
  tar -C "$root/sdk" --exclude node_modules --exclude dist -cf - typescript testdata | tar -C "$tmp/sdk" -xf -
  cp "$root/tsconfig.base.json" "$tmp/"
  cd "$tmp/sdk/typescript"
  local range
  range=$(node -p 'require("./package.json").peerDependencies.e2b')
  echo "== typescript: newest e2b within $range"
  echo "   newest on npm: e2b $(pnpm view e2b version 2>/dev/null || echo unknown)"
  pnpm pkg set "devDependencies.e2b=$range"
  pnpm install --ignore-workspace --lockfile=false --silent
  echo "   testing: e2b $(node -p 'require("./node_modules/e2b/package.json").version')"
  pnpm run --silent lint
  pnpm run --silent test
}

[ "$which" = typescript ] || (python_check)
[ "$which" = python ] || (typescript_check)
echo "latest-e2b-check: ok"
