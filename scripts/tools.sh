#!/usr/bin/env bash
# Pin development tools inside the checkout. Do not modify system packages.
set -euo pipefail
cd "$(dirname "$0")/.."
platform="$(uname -s | tr '[:upper:]' '[:lower:]')-$(uname -m)"
case "$platform" in
  linux-x86_64) platform=linux-amd64 ;;
  linux-aarch64) platform=linux-arm64 ;;
  darwin-x86_64) platform=darwin-amd64 ;;
esac
tool=all
if [ "$#" -gt 0 ]; then tool="$1"; fi
if [ "$#" -gt 1 ]; then platform="$2"; fi
case "$platform" in
  darwin-arm64)
    serverdigest=044d862050281581b4fa73c2c5386cfaa084345e644d7091d7528653ce447152
    godigest=fc3e42ad253316ca380b8c79650e5949a2070035240bcba14020400eef19d2b0
    rdigest=0962c515acd9fb6937a658e9d8505200f72a6a0c6a2d334c0290b8002377dfb7 ;;
  darwin-amd64)
    serverdigest=d00e3476d604181f2fdbd826ff65fc150c16ae985b3b0f77b262df7e18b8a707
    godigest=830cfc7aa9cac957f03908131bee2a0e0e5d5b22f1596e2b5dcdd8740e1ee597
    rdigest=21f0070ef2bc6f3da2e33c070628e3e026e5237ba5fcddb1f9e0e8cabdd809d5 ;;
  linux-arm64)
    serverdigest=1ed250ee1cc6229ca0d22085616292233d9714d4820bf5e4c37e1b29fc4de8ea
    godigest=6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb
    rdigest=1188daded239bccb5952a01d2ad33e77a0d3dc34f9d9fc1e7fdda618d44938ef ;;
  linux-amd64)
    serverdigest=822e3d7211077305ec358a8c6548ef46307ae53f71bc6a4a6da72ac53e35e007
    godigest=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91
    rdigest=0ccd9fa7885074a24603b051e01bf9bd8b5e45d6a1791e9d9887e9e9372107f7 ;;
  *) echo "Unsupported platform $platform" >&2; exit 1 ;;
esac
mkdir -p .tools/bin
tmp="$(mktemp -d .tools/fetch.XXXXXXXX)"
trap 'rm -rf "$tmp"' EXIT
fetch_checked() {
  curl --proto '=https' --proto-redir '=https' --retry 3 -fsSL -o "$tmp/archive" "$1"
  if command -v sha256sum >/dev/null; then
    echo "$2  $tmp/archive" | sha256sum -c -
  else
    echo "$2  $tmp/archive" | shasum -a 256 -c -
  fi
}
if [ "$tool" = all ] && [ ! -x .tools/rest-server/rest-server ]; then
  name="rest-server_0.15.0_$(printf %s "$platform" | tr - _)"
  fetch_checked "https://github.com/restic/rest-server/releases/download/v0.15.0/$name.tar.gz" "$serverdigest"
  tar -xzf "$tmp/archive" -C "$tmp" "$name/rest-server"
  mkdir -p .tools/rest-server
  mv "$tmp/$name/rest-server" .tools/rest-server/rest-server
fi
if [ "$tool" = all ] && [ ! -x .tools/go/bin/go ]; then
  fetch_checked "https://go.dev/dl/go1.27.5.$platform.tar.gz" "$godigest"
  tar -xzf "$tmp/archive" -C "$tmp"
  mv "$tmp/go" .tools/go
fi
dest=.tools/bin
if [ "$#" -gt 1 ]; then dest=".tools/$platform"; fi
mkdir -p "$dest"
if [ ! -x "$dest/restic" ]; then
  name="$(printf %s "$platform" | tr - _)"
  fetch_checked "https://github.com/restic/restic/releases/download/v0.20.0/restic_0.20.0_$name.bz2" "$rdigest"
  bzip2 -dc "$tmp/archive" > "$tmp/restic"
  chmod 755 "$tmp/restic"
  mv "$tmp/restic" "$dest/restic"
fi
if [ "$tool" = all ]; then
  .tools/go/bin/go version | grep -F 'go1.27.5 '
  .tools/bin/restic version | grep -F 'restic 0.20.0 '
  .tools/rest-server/rest-server --version | grep -F 'rest-server 0.15.0 '
fi
