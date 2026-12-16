#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Mandatory pre-release verification gate for PhotoDew Agent:
# 1) Go race-enabled unit tests
# 2) Compile native binary
# 3) Real Chromium Playwright UI-level full user-journey E2E acceptance

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

echo "==> [1/3] Running Go unit tests (-race)..."
go test -race -v ./internal/server/... ./internal/fonts/... ./internal/i18n/... ./internal/catalog/... ./internal/updater/... ./internal/icc/... ./internal/assets/... ./internal/workspace/... ./internal/models/...

TMP_BIN="$(mktemp -t photodew-agent-e2e-XXXXXX)"
trap 'rm -f "$TMP_BIN"' EXIT

echo "==> [2/3] Building photodew-agent binary..."
go build -o "$TMP_BIN" ./cmd/photodew-agent

echo "==> [3/3] Running UI-level user-journey E2E acceptance..."
if [ ! -d "$ROOT/e2e/node_modules/playwright" ]; then
  if [ -d "/Users/baoguoqiang/workspace/photoia/apps/v2/node_modules/playwright" ]; then
    export NODE_PATH="/Users/baoguoqiang/workspace/photoia/apps/v2/node_modules"
  else
    (cd "$ROOT/e2e" && npm ci --no-audit --no-fund)
  fi
fi

AGENT_BIN="$TMP_BIN" node "$ROOT/e2e/gui-e2e.mjs"
