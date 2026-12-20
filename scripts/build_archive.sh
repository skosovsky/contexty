#!/bin/sh
set -eu
umask 077
export GOWORK=off GOTOOLCHAIN=local
mkdir -m 700 "$1"
work=$(cd "$1" && pwd)
mkdir "$work/pinned"
cp scripts/archive_codec.go "$work/pinned/main.go"
printf 'module example.invalid/archive\n\ngo 1.27.5\n\nrequire github.com/skosovsky/contexty v0.13.4\n' > "$work/pinned/go.mod"
grep '^github.com/skosovsky/contexty ' testdata/v0.13.4/go.sum.txt > "$work/pinned/go.sum"
(cd "$work/pinned" && go build -mod=readonly -o ../old main.go && go mod verify)
go build -mod=readonly -o "$work/new" scripts/archive_codec.go
