#!/bin/sh

set -eu

root="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
go_bin="$root/.tools/go/bin/go"

if [ ! -x "$go_bin" ]; then
    "$root/scripts/setup-go.sh"
fi

export GOCACHE="$root/.tools/gocache"
export GOENV=off
export GOMODCACHE="$root/.tools/gomodcache"
export GOPATH="$root/.tools/gopath"
export GOTOOLCHAIN=local
export PATH="$(dirname -- "$go_bin"):$PATH"

exec "$go_bin" "$@"
