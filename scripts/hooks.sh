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
if [ -L "$hook" ] && [ "$(readlink "$hook")" = "$target" ]; then
  exit 0
fi
if [ -e "$hook" ] || [ -L "$hook" ]; then
  echo 'Existing hook left intact. Integrate .githooks/pre-commit into that hook.' >&2
  exit 1
fi
mkdir -p "$(dirname "$hook")"
ln -s "$target" "$hook"
