#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "Usage: $0 [amd64|arm64] OUT_DIR" >&2
  exit 2
}

case $# in
  1) arch=arm64; out=$1 ;;
  2) arch=$1; out=$2 ;;
  *) usage ;;
esac
case $arch in
  amd64|arm64) ;;
  *) usage ;;
esac

mkdir -p -- "$out"
out=$(cd -- "$out" && pwd)
cd -- "$(dirname -- "$0")/.."
export GOOS=windows GOARCH="$arch" CGO_ENABLED=0

packages=$(go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./...)
while IFS= read -r pkg; do
  name=${pkg//\//_}.test.exe
  go test -c -o "$out/$name" "$pkg"
  echo "$pkg -> $name"
done <<< "$packages"

for cmd in noctis noctis-broker; do
  go build -o "$out/$cmd.exe" "./cmd/$cmd"
  echo "./cmd/$cmd -> $cmd.exe"
done
go build -o "$out/noctis-host.exe" .
echo ". -> noctis-host.exe"

# The fixtures, and the module's go.mod and Go sources: a test binary runs in its
# package's directory, and the tests that check the source itself (the i18n
# catalog against every key the code uses) walk up to go.mod and read it.
{ find . -type d -name testdata -prune -print0; find . -path '*/testdata' -prune -o \( -name go.mod -o -name '*.go' \) -type f -print0; } |
  COPYFILE_DISABLE=1 tar -czf "$out/testdata.tgz" --null -T -
echo "Fixtures and sources -> testdata.tgz"
