#!/usr/bin/env bash
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
if git config --get core.hooksPath >/dev/null; then
  if [ "$(git config --get core.hooksPath)" = .githooks ]; then
    exit 0
  fi
  echo 'Existing hooksPath detected. Integrate .githooks/pre-commit into the current manager.' >&2
  exit 1
fi
hook=$(git rev-parse --git-path hooks/pre-commit)
target="$PWD/.githooks/pre-commit"
if [ ! -x "$target" ]; then
  echo 'Missing executable .githooks/pre-commit' >&2
  exit 1
fi
mkdir -p "$(dirname "$hook")"
tmp=$(mktemp "$hook.XXXXXXXX")
trap 'rm -f "$tmp"' EXIT
cat >"$tmp" <<'DISPATCH'
#!/bin/sh
set -eu
root=$(git rev-parse --show-toplevel)
exec "$root/.githooks/pre-commit" "$@"
DISPATCH
chmod 755 "$tmp"
if [ ! -e "$hook" ] && [ ! -L "$hook" ]; then
  ln "$tmp" "$hook"
  exit 0
fi
if [ ! -L "$hook" ] && [ -f "$hook" ] && [ -x "$hook" ] && cmp -s "$tmp" "$hook"; then
  exit 0
fi
# Only migrate our old absolute symlink, never a manager or a custom hook.
if [ -L "$hook" ] && [ -f "$hook" ] && cmp -s "$hook" "$target"; then
  old=$(readlink "$hook")
  if git worktree list --porcelain | grep -Fx -- "worktree ${old%/.githooks/pre-commit}" >/dev/null && [[ "$old" == /*/.githooks/pre-commit ]]; then
    if [ "${MIGRATE_HOOK:-}" = 1 ]; then
      mv -f "$tmp" "$hook"
      exit 0
    fi
    echo 'Legacy worktree link. With approval run MIGRATE_HOOK=1 make hooks.' >&2
    exit 1
  fi
fi
echo 'Existing hook left intact. Integrate .githooks/pre-commit into that hook.' >&2
exit 1
