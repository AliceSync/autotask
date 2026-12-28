#!/bin/sh
# Run Go checks offline. Integration tests create temporary loopback servers
# and use only fixed local fixtures for program execution.
set -eu
cd "$(dirname "$0")"
export GOENV=off GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off
export GOVCS='*:off' CGO_ENABLED=0 GOFLAGS='' GOTELEMETRY=off
export GONOPROXY=none GOPRIVATE='' GONOSUMDB=''
check_suite() {
  go vet -buildvcs=false -mod=readonly "$@" ./...
  go test -buildvcs=false -mod=readonly -count=1 -shuffle=on "$@" ./...
}
case "${1:-standard}" in
  standard) check_suite ;;
  utls) go mod verify -modfile=utls.mod; check_suite -modfile=utls.mod -tags=utls ;;
  all) check_suite; go mod verify -modfile=utls.mod; check_suite -modfile=utls.mod -tags=utls ;;
  *) printf '%s\n' '用法  ./check.sh [standard|utls|all]' >&2; exit 2 ;;
esac
