#!/usr/bin/env bash
set -euo pipefail

base="${1:?base ref required}"

if git log --no-merges --format=%B "$base..HEAD" | grep -inE '^co-authored-by:|generated with'; then
  echo "commit messages must carry no attribution trailers" >&2
  exit 1
fi
