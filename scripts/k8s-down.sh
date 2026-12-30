#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

cluster="jobradar42"

if [[ -n "${TOOLS:-}" ]] && [[ -x "$TOOLS/bin/kind" ]]; then
  kind="$TOOLS/bin/kind"
elif [[ -x "$root/.tools/bin/kind" ]]; then
  kind="$root/.tools/bin/kind"
else
  kind="kind"
fi

if "$kind" get clusters | grep -qx "$cluster"; then
  "$kind" delete cluster --name "$cluster"
else
  printf '%s\n' "cluster $cluster absent, nothing to delete"
fi
