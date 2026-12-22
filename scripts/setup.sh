#!/usr/bin/env bash
# Bootstrap a Debian/Ubuntu worker or use an existing matching Go toolchain.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off GOTOOLCHAIN=local
version=$(awk '$1=="go" {print $2}' go.mod)
tools="$PWD/.tools"
export GOBIN="$tools/bin" PATH="$tools/bin:$tools/go$version/bin:$PATH"
mkdir -p "$GOBIN"

if [[ $(uname -s) == Linux ]]; then
  for cmd in git make python3 cc curl tar gzip sha256sum; do
    if ! command -v "$cmd" >/dev/null || [[ ! -s /etc/ssl/certs/ca-certificates.crt ]]; then
      if [[ $EUID != 0 ]] || ! command -v apt-get >/dev/null; then
        echo "Install git make python3 build-essential curl tar gzip coreutils ca-certificates first" >&2
        exit 1
      fi
      export DEBIAN_FRONTEND=noninteractive
      apt-get update
      apt-get install -y --no-install-recommends git make python3 build-essential curl tar gzip coreutils ca-certificates
      break
    fi
  done
fi

if [[ $(go env GOVERSION 2>/dev/null || true) != "go$version" ]]; then
  case "$(uname -s)-$(uname -m)-$version" in
    Linux-x86_64-1.27.5) arch=amd64; sha=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91 ;;
    Linux-aarch64-1.27.5) arch=arm64; sha=6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb ;;
    *) echo "Install Go $version for this platform and retry" >&2; exit 1 ;;
  esac
  temp=$(mktemp -d "$tools/download.XXXXXXXX")
  trap 'rm -rf "$temp"' EXIT
  curl -fsSL --retry 3 "https://dl.google.com/go/go$version.linux-$arch.tar.gz" -o "$temp/go.tar.gz"
  printf '%s  %s\n' "$sha" "$temp/go.tar.gz" | sha256sum -c -
  tar -C "$temp" -xzf "$temp/go.tar.gz"
  mv -T "$temp/go" "$tools/go$version"
fi

go version
install_tool() {
  local name=$1 module=$2 tag=$3
  if [[ -x "$GOBIN/$name" ]] && go version -m "$GOBIN/$name" |
      awk -v tag="$tag" -v version="go$version" 'NR==1 {ok=($NF==version)} $1=="mod" && $3==tag {found=1} END {exit !(ok && found)}'; then
    return
  fi
  go install "$module@$tag"
}
install_tool golangci-lint github.com/golangci/golangci-lint/v2/cmd/golangci-lint v2.16.0
install_tool govulncheck golang.org/x/vuln/cmd/govulncheck v1.11.0
modules=$(make --no-print-directory -s modules)
for module in $modules; do
  (cd "$module" && go mod download && go mod verify)
done
