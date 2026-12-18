#!/bin/bash

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"

echo "==> Building and testing config-api (Vitest)..."
(
    cd "${ROOT_DIR}/packages/config-api"
    npm run build
    npm test -- --run
    mkdir -p "${ROOT_DIR}/apps/finicky/src/assets"
    cp dist/finickyConfigAPI.js "${ROOT_DIR}/apps/finicky/src/assets/finickyConfigAPI.js"
)

echo ""
echo "==> Running Go test suite with race detector..."
(
    cd "${ROOT_DIR}/apps/finicky/src"
    go test -race -count=1 ./...
)

echo ""
echo "==> Running Go test suite with strict performance budgets..."
(
    cd "${ROOT_DIR}/apps/finicky/src"
    go test -count=1 ./...
)

echo ""
echo "==> Running Go performance benchmarks..."
(
    cd "${ROOT_DIR}/apps/finicky/src"
    go test -run=^$ -bench=. -benchmem -benchtime=500ms ./...
)
