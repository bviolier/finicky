#!/bin/bash

set -euo pipefail

# Build config-api
(
    cd packages/config-api
    npm run build
    npm run generate-types

    cd ../../
    mkdir -p apps/finicky/src/assets
    cp packages/config-api/dist/finickyConfigAPI.js apps/finicky/src/assets/finickyConfigAPI.js
)

copy_assets() {
    local APP_NAME=$1
    cp packages/config-api/dist/finicky.d.ts "apps/finicky/build/${APP_NAME}/Contents/Resources/finicky.d.ts"
    rsync -a --exclude='menu.iconset' apps/finicky/assets/ "apps/finicky/build/${APP_NAME}/Contents/"
}

sign_app() {
    local APP_NAME=$1
    # Ad-hoc sign the bundle so Info.plist is bound and Identifier=se.johnste.finicky
    # (required by macOS TCC for Accessibility & App Data permissions).
    codesign --force --deep --sign - "apps/finicky/build/${APP_NAME}"
}

build_arch() {
    local ARCH=$1
    local APP_NAME="Finicky-${ARCH}.app"

    mkdir -p "apps/finicky/build/${APP_NAME}/Contents/MacOS"
    mkdir -p "apps/finicky/build/${APP_NAME}/Contents/Resources"

    if [ "$ARCH" = "amd64" ]; then
        export GOARCH=amd64
        export CGO_CFLAGS="-target x86_64-apple-macos12.0"
        export CGO_LDFLAGS="-target x86_64-apple-macos12.0"
    else
        export GOARCH=arm64
        export CGO_CFLAGS="-mmacosx-version-min=12.0"
        export CGO_LDFLAGS="-mmacosx-version-min=12.0"
    fi

    export CGO_ENABLED=1
    export CC=clang

    go build -C apps/finicky/src -o "../build/${APP_NAME}/Contents/MacOS/Finicky"
}

if [ "${BUILD_UNIVERSAL:-0}" = "1" ]; then
    build_arch arm64
    build_arch amd64

    APP_NAME="Finicky.app"
    mkdir -p "apps/finicky/build/${APP_NAME}/Contents/MacOS"
    mkdir -p "apps/finicky/build/${APP_NAME}/Contents/Resources"

    lipo -create \
        apps/finicky/build/Finicky-arm64.app/Contents/MacOS/Finicky \
        apps/finicky/build/Finicky-amd64.app/Contents/MacOS/Finicky \
        -output "apps/finicky/build/${APP_NAME}/Contents/MacOS/Finicky"

    lipo -info "apps/finicky/build/${APP_NAME}/Contents/MacOS/Finicky"
    copy_assets "${APP_NAME}"
    sign_app "${APP_NAME}"

elif [ -n "${BUILD_TARGET_ARCH:-}" ]; then
    APP_NAME="Finicky-${BUILD_TARGET_ARCH}.app"
    build_arch "${BUILD_TARGET_ARCH}"
    copy_assets "${APP_NAME}"
    sign_app "${APP_NAME}"

else
    # Local build — native arch only
    APP_NAME="Finicky.app"
    NATIVE_ARCH="$(uname -m)"
    if [ "$NATIVE_ARCH" = "x86_64" ]; then
        GO_ARCH="amd64"
    else
        GO_ARCH="arm64"
    fi

    build_arch "${GO_ARCH}"

    rm -rf "apps/finicky/build/${APP_NAME}"
    mv "apps/finicky/build/Finicky-${GO_ARCH}.app" "apps/finicky/build/${APP_NAME}"
    copy_assets "${APP_NAME}"
    sign_app "${APP_NAME}"

    rm -rf /Applications/Finicky.app
    cp -r "apps/finicky/build/${APP_NAME}" /Applications/
fi

echo "Build complete ✨"
