#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
arch="$(docker info --format '{{.Architecture}}')"
case "$arch" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) echo "Unsupported Docker architecture" >&2; exit 2 ;;
esac
image=postgres:17-alpine@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325
mkdir -p .build
bash scripts/tools.sh restic "linux-$arch"
GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go test -mod=readonly -tags postgres -c ./internal/engine -o .build/postgres.test
docker run --rm --network none --user postgres --cap-drop ALL --security-opt no-new-privileges \
  --tmpfs /bh-small:rw,noexec,nosuid,size=4m,mode=1777 \
  --env BH_TEST_CONTAINER=isolated --env HOME=/tmp \
  --mount "type=bind,src=$PWD/.tools/linux-$arch/restic,dst=/usr/local/bin/restic,readonly" \
  --mount "type=bind,src=$PWD/.build/postgres.test,dst=/tmp/postgres.test,readonly" \
  --entrypoint /tmp/postgres.test "$image" -test.run '^(TestPostgresRoundTrip|TestStorageFull)$' -test.v -test.timeout 4m
