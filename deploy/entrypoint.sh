#!/bin/sh
set -eu
umask 077

if [ "${1:-}" = from-secret ]; then
    # Kubernetes projects Secret keys as symlinks. Preserve the application's
    # private regular file requirement without changing the read-only mount.
    case "${2:-}" in hub|worker) role=$2 ;; *) exit 2 ;; esac
    private=$(mktemp -d /tmp/backup-hub.XXXXXXXX)
    for file in /config/*; do
        cp -L "$file" "$private/"
    done
    if [ "$role" = hub ]; then
        mkdir "$private/projects"
        for file in /projects/*.json; do
            [ -f "$file" ] || continue
            cp -L "$file" "$private/projects/"
        done
    else
        mkdir -p /state/sandbox /state/recovery
    fi
    set -- "$role" --config "$private/$role.json"
fi

exec backup-hub "$@"
