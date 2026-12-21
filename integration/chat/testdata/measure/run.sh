#!/bin/sh
# Run from the repository root with the pinned dependencies in the module cache.
set -eu
export GOWORK=off GOTOOLCHAIN=local GOPROXY=off
root=$PWD
fixtures=integration/chat/testdata/measure
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp "$fixtures/go.mod.txt" "$work/go.mod"
cp "$fixtures/go.sum.txt" "$work/go.sum"
cp "$fixtures/native_test.go.txt" "$work/native_test.go"
cp integration/chat/cmd/recipe/measure_test.go "$work/"
cd "$work"
go mod edit -replace="github.com/skosovsky/contexty=$root" \
  -replace="github.com/skosovsky/contexty/integration/chat=$root/integration/chat"
go test -mod=readonly -count=2 -v .
