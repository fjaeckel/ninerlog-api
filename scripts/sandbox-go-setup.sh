#!/usr/bin/env bash
# Builds the go.mod toolchain from source and resolves modules through GitHub
# mirrors, for sandboxes whose egress allows github.com but not
# proxy.golang.org or the vanity module hosts.
#
# Usage: bash scripts/sandbox-go-setup.sh [workdir]   (default: $HOME/.sandbox-go)
# Then:  source <workdir>/env.sh && make test
#
# Nothing in the repository is modified: replaces live in a scratch modfile
# selected via GOFLAGS=-modfile.
set -euo pipefail

REPO="$(cd "$(dirname "$0")/.." && pwd)"
WORK="${1:-$HOME/.sandbox-go}"
GOVER="$(awk '/^go /{print $2; exit}' "$REPO/go.mod")"
LINTVER="2.15.0"
mkdir -p "$WORK/bin"

if [ ! -x "$WORK/go/bin/go" ] || ! "$WORK/go/bin/go" version | grep -q "go$GOVER "; then
  BOOT="$(command -v go || true)"
  [ -n "$BOOT" ] || { echo "a bootstrap go (>= 1.24.6) must be on PATH" >&2; exit 1; }
  rm -rf "$WORK/go"
  git clone -q --depth 1 --branch "go$GOVER" https://github.com/golang/go "$WORK/go"
  (cd "$WORK/go/src" && GOROOT_BOOTSTRAP="$(cd / && GOTOOLCHAIN=local "$BOOT" env GOROOT)" GOTOOLCHAIN=local ./make.bash)
fi

if [ ! -x "$WORK/bin/golangci-lint" ]; then
  curl -sSfL "https://github.com/golangci/golangci-lint/releases/download/v$LINTVER/golangci-lint-$LINTVER-linux-amd64.tar.gz" \
    | tar xz -C "$WORK" --strip-components=1 "golangci-lint-$LINTVER-linux-amd64/golangci-lint"
  mv "$WORK/golangci-lint" "$WORK/bin/"
fi

# Module path prefix -> GitHub mirror; versions come from go.mod / go.sum.
mirror() {
  case "$1" in
    golang.org/x/*) echo "github.com/golang/${1#golang.org/x/}" ;;
    google.golang.org/protobuf) echo "github.com/protocolbuffers/protobuf-go" ;;
    gopkg.in/ini.v1) echo "github.com/go-ini/ini" ;;
    gopkg.in/yaml.v3) echo "github.com/go-yaml/yaml/v3" ;;
    go.yaml.in/yaml/v*) echo "github.com/yaml/go-yaml/${1##*/}" ;;
    go.mongodb.org/mongo-driver/v2) echo "github.com/mongodb/mongo-go-driver/v2" ;;
  esac
}

cp "$REPO/go.mod" "$WORK/dev.mod"
cp "$REPO/go.sum" "$WORK/dev.sum"
{
  echo; echo "replace ("
  # go.mod's version wins; otherwise the highest go.sum version.
  { awk '{print $1, $2}' "$REPO/go.sum" | sed 's#/go.mod$##' | sort -u -k1,1 -k2,2V | sed 's/^/0 /'
    awk '/^\t[a-z]/ && NF>=2 {print "1", $1, $2} /^require [a-z]/ {print "1", $2, $3}' "$REPO/go.mod"
  } | awk '{if ($1=="1") {pin[$2]=$3} else {v[$2]=$3}} END {for (m in v) print m, (m in pin ? pin[m] : v[m])}' | sort |
  while read -r mod ver; do
    m="$(mirror "$mod")"
    if [ -n "$m" ]; then echo "	$mod => $m $ver"; fi
  done
  echo ")"
} >> "$WORK/dev.mod"

cat > "$WORK/env.sh" <<EOF
export PATH="$WORK/go/bin:$WORK/bin:\$PATH"
export GOTOOLCHAIN=local GOPROXY=direct GOSUMDB=off GONOSUMDB='*'
export GOFLAGS="-modfile=$WORK/dev.mod -mod=mod"
export NO_PROXY=localhost,127.0.0.1 no_proxy=localhost,127.0.0.1
EOF

# shellcheck source=/dev/null
. "$WORK/env.sh"
(cd "$REPO" && go build ./... && go vet ./internal/api/... >/dev/null)
echo "ready: source $WORK/env.sh"
