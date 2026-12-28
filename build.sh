#!/bin/sh
# Build with the locally installed Go toolchain only. There is deliberately
# no install, bootstrap, proxy fallback, VCS lookup or frontend build step.
set -eu
cd "$(dirname "$0")"
export GOENV=off GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off
export GOVCS='*:off' CGO_ENABLED=0 GOFLAGS='' GOTELEMETRY=off
export GONOPROXY=none GOPRIVATE='' GONOSUMDB=''
umask 022
mkdir -p bin
build_standard() {
  go build -mod=readonly -buildvcs=false -trimpath -ldflags="-s -w" -o bin/autotask .
}
build_utls() {
  test -s utls.sum || { printf '%s\n' '缺少 utls.sum，已停止。' >&2; exit 1; }
  go mod verify -modfile=utls.mod
  go build -mod=readonly -modfile=utls.mod -tags=utls -buildvcs=false -trimpath -ldflags="-s -w" -o bin/autotask-utls .
}
case "${1:-standard}" in
  standard) build_standard ;;
  utls) build_utls ;;
  all) build_standard; build_utls ;;
  *) printf '%s\n' '用法  ./build.sh [standard|utls|all]' >&2; exit 2 ;;
esac
