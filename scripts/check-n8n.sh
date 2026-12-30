#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

fail() { printf '%s\n' "$*" >&2; exit 1; }

command -v jq >/dev/null 2>&1 || fail "jq is required"

dir="automation/n8n/workflows"
[[ -d "$dir" ]] || fail "$dir is missing"

expected=(01-job-digest 02-email-job-ingestion 03-application-tracker 04-source-discovery 05-budget-alert 06-optional-ai-enrichment 07-follow-up-reminders)
n="$(find "$dir" -maxdepth 1 -type f -name '*.json' | grep -c .)"
[[ "$n" -eq 7 ]] || fail "expected 7 workflow files, found $n"

secret='(xox[baprs]-[A-Za-z0-9-]{10,}|sk-[A-Za-z0-9]{20,}|ghp_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|Bearer [A-Za-z0-9._~+/-]{20,}|[0-9]{8,10}:AA[A-Za-z0-9_-]{30,})'

checks="$(cat <<'JQEOF'
[
  (if (has("name") and has("nodes") and has("connections") and has("settings")) then empty else "missing export keys" end),
  (if .active == false then empty else "active must be false" end),
  ([.nodes[].credentials // {} | to_entries[] | .value | select(type == "object") | select(has("id"))] | if length > 0 then "credential entry carries an id" else empty end),
  ([.nodes[] | select(.type | test("webhook|formTrigger|chatTrigger"; "i"))] | if length > 0 then "webhook node present" else empty end),
  ([.nodes[] | select((.type | test("Trigger$")) and (.type != "n8n-nodes-base.scheduleTrigger") and (.type != "n8n-nodes-base.manualTrigger"))] | if length > 0 then "disallowed trigger type" else empty end),
  ([.nodes[] | select(.type == "n8n-nodes-base.wait") | select(.parameters.resume == "webhook" or .parameters.resume == "form")] | if length > 0 then "wait node resumes on a public webhook" else empty end),
  ([.nodes[] | select(.type | startswith("n8n-nodes-base.") | not)] | if length > 0 then "community node present" else empty end),
  ([.. | strings | select(test($secret))] | if length > 0 then "secret-like string present" else empty end),
  (if ([.nodes[] | select(.type == "n8n-nodes-base.scheduleTrigger" or .type == "n8n-nodes-base.manualTrigger")] | length) > 0 then empty else "no schedule or manual trigger" end),
  ([.nodes[] | select(.type == "n8n-nodes-base.httpRequest") | select(.parameters.url | contains("JOBRADAR_BASE_URL")) | select(.parameters.url | contains("$env.JOBRADAR_BASE_URL") | not)] | if length > 0 then "backend url not taken from env" else empty end),
  (.nodes[] | select(.type == "n8n-nodes-base.httpRequest") | .name as $node |
    (if ((.retryOnFail == true) and (.maxTries >= 2) and (.maxTries <= 3)) or ((.retryOnFail == false) and (.maxTries == 1)) then empty else $node + ": retries not bounded" end),
    (if (.parameters.method == "POST") and (.parameters.url | contains("JOBRADAR_BASE_URL")) then
      (if (.parameters.sendHeaders == true) and ([.parameters.headerParameters.parameters[]? | select(.name == "Idempotency-Key")] | length > 0) then empty else $node + ": write without Idempotency-Key" end)
    else empty end),
    (if .parameters.url | contains("JOBRADAR_BASE_URL") then
      (if (.parameters.authentication == "genericCredentialType") and ((.credentials.httpHeaderAuth.name // "") | length > 0) then empty else $node + ": backend call without credential reference" end)
    else empty end)
  )
]
JQEOF
)"

for name in "${expected[@]}"; do
  f="$dir/$name.json"
  [[ -f "$f" ]] || fail "missing workflow $f"
  jq empty "$f" || fail "invalid JSON: $f"
  v="$(jq -r --arg secret "$secret" "$checks"' | .[]' "$f")"
  [[ -z "$v" ]] || fail "$f:
$v"
done

printf '%s\n' "structural checks ok for all seven workflows"

command -v docker >/dev/null 2>&1 || fail "docker is required for the import check"

out="$(docker run --rm --network none --entrypoint n8n \
  -e N8N_DIAGNOSTICS_ENABLED=false \
  -e N8N_VERSION_NOTIFICATIONS_ENABLED=false \
  -e N8N_TEMPLATES_ENABLED=false \
  -e N8N_USER_FOLDER=/tmp/n8n \
  -v "$PWD/$dir:/workflows:ro" \
  n8nio/n8n:3.7.6@sha256:159f0a34add1ebc16dfc788997f2c2d7efafc505527ce735564245520df7d7b4 \
  import:workflow --separate --input=/workflows 2>&1)" || { printf '%s\n' "$out" >&2; fail "n8n import command failed"; }

printf '%s\n' "$out"
printf '%s\n' "$out" | grep -Eq 'Successfully imported 7 workflows' || fail "import did not report all seven workflows"

printf '%s\n' "check-n8n ok"
