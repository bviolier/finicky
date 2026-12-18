#!/bin/bash
set -euo pipefail

(
    cd packages/config-api
    npm ci
)

(
    cd apps/finicky/src
    go mod tidy
)
