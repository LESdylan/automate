#!/usr/bin/env bash
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

checked='\.(sh|bash|ya?ml|sql|tf|tfvars|hcl|toml|mk|tpl|conf)$|(^|/)(Makefile|Dockerfile|\.gitignore|\.dockerignore|\.helmignore)$'

found=0
while IFS= read -r file; do
  [[ -f "$file" ]] || continue
  awk '
    FNR == 1 && /^#!/ { next }
    /^# syntax=/ { next }
    /^[[:space:]]*#/ || /[[:space:]]#[[:space:]]/ || /\{\{-?[[:space:]]*\/\*/ { bad = 1; printf "%s:%d: %s\n", FILENAME, FNR, $0; next }
    FILENAME ~ /\.(tf|tfvars|hcl)$/ && (/^[[:space:]]*(\/\/|\/\*)/ || /[[:space:]]\/\/[[:space:]]/) { bad = 1; printf "%s:%d: %s\n", FILENAME, FNR, $0 }
    FILENAME ~ /\.sql$/ && (/--/ || /\/\*/) { bad = 1; printf "%s:%d: %s\n", FILENAME, FNR, $0 }
    END { exit bad }
  ' "$file" || found=1
done < <(git ls-files -co --exclude-standard | grep -E "$checked" | grep -v "^\.agents/skills/" || true)

if [[ "$found" -ne 0 ]]; then
  echo "comments are not allowed in source files" >&2
fi
exit "$found"
