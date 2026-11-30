#!/usr/bin/env bash
# Сборка Windows-версий Nym Vanity (Go 1.24+, без cgo)
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p dist
export GOOS=windows GOARCH=amd64 CGO_ENABLED=0
go build -trimpath -ldflags "-s -w -H windowsgui -X main.buildKind=gui" -o dist/nym-vanity.exe .
go build -trimpath -ldflags "-s -w" -o dist/nym-vanity-cli.exe .
GOOS= GOARCH= go run ./tools/pestack dist/nym-vanity.exe dist/nym-vanity-cli.exe
echo "OK: dist/"
