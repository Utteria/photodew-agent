#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Mandatory pre-release verification gate for PhotoDew Agent:
# 1) Go vet static analysis
# 2) Go race-enabled unit tests (100% offline & deterministic)
# 3) Cloudflare fonts/downloads mirror unit tests (Miniflare / Vitest)
# 4) Compile native binary
# 5) Real Chromium Playwright UI-level offline hermetic user-journey E2E acceptance

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

GO_TAGS=()
if [ "$(uname -s)" = "Linux" ] && command -v pkg-config >/dev/null 2>&1; then
  if pkg-config --exists webkit2gtk-4.1 && ! pkg-config --exists webkit2gtk-4.0; then
    GO_TAGS=(-tags webkit2_41)
  fi
fi

echo "==> [1/6] Running Copy Compliance Dual CI Locks + fault-injection self-tests..."
node "$ROOT/scripts/check-copy-compliance.test.mjs"
node "$ROOT/scripts/check-copy-compliance.mjs"

echo "==> [2/6] Running go vet..."
go vet ${GO_TAGS[@]+"${GO_TAGS[@]}"} ./...

echo "==> [3/6] Running Go unit tests (-race -count=1)..."
go test -race -count=1 ${GO_TAGS[@]+"${GO_TAGS[@]}"} ./...

echo "==> [4/6] Running cloudflare-fonts-mirror unit tests..."
(cd "$ROOT/cloudflare-fonts-mirror" && npm ci --no-audit --no-fund && npm test)

TMP_BIN="$(mktemp -t photodew-agent-e2e-XXXXXX)"
trap 'rm -f "$TMP_BIN"' EXIT

echo "==> [5/6] Building photodew-agent binary..."
go build ${GO_TAGS[@]+"${GO_TAGS[@]}"} -o "$TMP_BIN" ./cmd/photodew-agent

echo "==> [6/6] Installing e2e dependencies & running offline hermetic GUI E2E acceptance..."
(cd "$ROOT/e2e" && npm ci --no-audit --no-fund)

AGENT_BIN="$TMP_BIN" node "$ROOT/e2e/gui-e2e.mjs"
