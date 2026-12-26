#!/usr/bin/env bash
# Use a new, private operator directory. Never mount a pre-existing installation.
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
case "${1:-}" in
    compose|k3s) mode=$1 ;;
    *) echo "Usage: bash deploy/init.sh compose|k3s [local-port]" >&2; exit 2 ;;
esac
port=${2:-8443}
[[ $# -le 2 && $port =~ ^[1-9][0-9]{0,4}$ && $port -le 65535 ]] || { echo "Invalid local port" >&2; exit 2; }
dir=${BH_DIR:-"$PWD/.runtime/$mode"}
image=${BH_IMAGE:-backup-hub:local}
docker image inspect "$image" >/dev/null
mkdir -p "$(dirname "$dir")"
mkdir "$dir"
dir=$(cd "$dir" && pwd -P)
uid=$(id -u)
gid=$(id -g)
if [ "$uid" = 0 ]; then
    uid=10001
    gid=10001
    chown "$uid:$gid" "$dir"
fi
docker run --pull=never --rm --network none --read-only --cap-drop ALL \
    --security-opt no-new-privileges --user "$uid:$gid" \
    --tmpfs /tmp:rw,noexec,nosuid,size=64m,mode=1777 \
    --mount "type=bind,src=$dir,dst=/out" "$image" \
    init-containers --dir /out/install --port "$port"
if [ "$mode" = compose ]; then
    printf 'BH_USER=%s:%s\nBH_PORT=%s\n' "$uid" "$gid" "$port" > "$dir/compose.env"
fi
echo "Created $dir/install. Protect the private files and keep authority offline."
