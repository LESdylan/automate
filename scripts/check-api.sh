#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

fail() { printf '%s\n' "$*" >&2; exit 1; }

command -v jq >/dev/null 2>&1 || fail "jq is required"

[[ -d api ]] || fail "api/ is missing"
[[ -d automation ]] || fail "automation/ is missing"
[[ -f api/openapi.yaml ]] || fail "api/openapi.yaml is missing"

while IFS= read -r file; do
  jq empty "$file" || fail "invalid JSON: $file"
done < <(find api automation -type f -name '*.json' | sort)

validator="$(cat <<'JQEOF'
def typeok($t; $d):
  if $t == "integer" then (($d|type) == "number" and $d == ($d|floor))
  elif $t == "number" then ($d|type) == "number"
  else ($d|type) == $t end;
def resolve($root; $ref):
  reduce ($ref | ltrimstr("#/") | split("/"))[] as $k ($root; .[$k]);
def validate($root; $s; $d; $p):
  if ($s|has("$ref")) then
    validate($root; resolve($root; $s["$ref"]); $d; $p)
  else
    [
      (if ($s|has("type")) then
        if any([$s.type] | flatten | .[]; typeok(.; $d)) then empty else $p + ": wrong type" end
      else empty end),
      (if ($s|has("enum")) then
        if any($s.enum[]; . == $d) then empty else $p + ": not in enum" end
      else empty end),
      (if ($s|has("const")) then
        if $s.const == $d then empty else $p + ": wrong const" end
      else empty end),
      (if ($d|type) == "object" then
        (if ($s|has("required")) then
          ($s.required[] | select(. as $k | ($d|has($k)) | not) | $p + ": missing " + .)
        else empty end),
        (if ($s.additionalProperties == false and ($s|has("properties"))) then
          ($d | keys_unsorted[] | select(. as $k | ($s.properties|has($k)) | not) | $p + ": extra " + .)
        else empty end),
        (if ($s|has("minProperties")) then
          if ($d|length) >= $s.minProperties then empty else $p + ": minProperties" end
        else empty end),
        (if ($s|has("properties")) then
          ($d | keys_unsorted[] | . as $k | select($s.properties | has($k)) | validate($root; $s.properties[$k]; $d[$k]; $p + "." + $k)[])
        else empty end)
      else empty end),
      (if ($d|type) == "array" then
        (if ($s|has("minItems")) then
          if ($d|length) >= $s.minItems then empty else $p + ": minItems" end
        else empty end),
        (if ($s|has("maxItems")) then
          if ($d|length) <= $s.maxItems then empty else $p + ": maxItems" end
        else empty end),
        (if ($s|has("items")) then
          ($d | to_entries[] | validate($root; $s.items; .value; $p + "[" + (.key|tostring) + "]")[])
        else empty end)
      else empty end),
      (if ($d|type) == "string" then
        (if ($s|has("minLength")) then
          if ($d|length) >= $s.minLength then empty else $p + ": minLength" end
        else empty end),
        (if ($s|has("maxLength")) then
          if ($d|length) <= $s.maxLength then empty else $p + ": maxLength" end
        else empty end),
        (if ($s|has("pattern")) then
          if ($d|test($s.pattern)) then empty else $p + ": pattern" end
        else empty end)
      else empty end),
      (if ($d|type) == "number" then
        (if ($s|has("minimum")) then
          if $d >= $s.minimum then empty else $p + ": minimum" end
        else empty end),
        (if ($s|has("maximum")) then
          if $d <= $s.maximum then empty else $p + ": maximum" end
        else empty end)
      else empty end)
    ]
  end;
JQEOF
)"

for schema in api/schemas/*.json; do
  name="$(basename "$schema" .json)"
  example="api/examples/$name.json"
  [[ -f "$example" ]] || fail "missing example for schema $name"
  jq -e '(.additionalProperties == false) and (.properties != null) and (.required != null) and (."$schema" == "https://json-schema.org/draft/2020-12/schema")' "$schema" >/dev/null || fail "schema lacks required structure: $schema"
  errors="$(jq -rn --slurpfile s "$schema" --slurpfile d "$example" "$validator"' validate($s[0]; $s[0]; $d[0]; "$") | .[]')"
  [[ -z "$errors" ]] || fail "example $example does not validate against $schema:
$errors"
done

for example in api/examples/*.json; do
  name="$(basename "$example" .json)"
  [[ -f "api/schemas/$name.json" ]] || fail "missing schema for example $name"
done

[[ -f api/schemas/envelope.json ]] || fail "missing envelope schema"
[[ -f api/examples/envelope.json ]] || fail "missing envelope example"

sed_prog="$(cat <<'SEDEOF'
s/^| `\([a-z][a-z]*\.[a-z_][a-z_]*\)` .*/\1/p
SEDEOF
)"
types="$(sed -n "$sed_prog" docs/architecture/n8n.md | sort -u)"
[[ -n "$types" ]] || fail "no event types found in docs/architecture/n8n.md"
count=0
while IFS= read -r t; do
  [[ -f "api/schemas/$t.json" ]] || fail "event type $t has no schema"
  [[ -f "api/examples/$t.json" ]] || fail "event type $t has no example"
  jq -e --arg t "$t" '.properties.type.const == $t' "api/schemas/$t.json" >/dev/null || fail "schema for $t has wrong type const"
  jq -e --arg t "$t" '.type == $t' "api/examples/$t.json" >/dev/null || fail "example for $t has wrong type"
  shared="$(jq -n --slurpfile env api/schemas/envelope.json --slurpfile ev "api/schemas/$t.json" '
    [$env[0].properties, $ev[0].properties] as [$e, $v] |
    ["id", "schema_version", "occurred_at", "correlation_id", "idempotency_key"] |
    map(select(($e[.] | del(.description, .title)) != ($v[.] | del(.description, .title)))) | length')"
  [[ "$shared" = "0" ]] || fail "envelope fields drift in schema $t"
  jq -e --arg t "$t" --slurpfile env api/schemas/envelope.json '($env[0].properties.type.enum | index($t)) != null' "api/schemas/$t.json" >/dev/null || fail "type $t missing from envelope enum"
  count=$((count + 1))
done <<< "$types"
[[ "$count" -eq 12 ]] || fail "expected 12 event types in the catalogue, found $count"

user_scoped=(job.matched application.created application.status_changed)
while IFS= read -r t; do
  if printf '%s\n' "${user_scoped[@]}" | grep -qw "$t"; then
    jq -e '(.properties | has("user_id")) and (.required | index("user_id") != null)' "api/schemas/$t.json" >/dev/null || fail "user-scoped event $t must require user_id"
  else
    jq -e '.properties | has("user_id") | not' "api/schemas/$t.json" >/dev/null || fail "event $t must not carry user_id"
  fi
done <<< "$types"

if command -v docker >/dev/null 2>&1; then
  cfg="$(mktemp -d)"
  trap 'rm -rf "$cfg"' EXIT
  printf 'extends:\n  - recommended\nrules:\n  no-invalid-media-type-examples: error\n  spec-example-values: error\n' > "$cfg/redocly.yaml"
  docker run --rm --network none \
    -v "$PWD:/spec:ro" -v "$cfg:/cfg:ro" \
    redocly/cli:2.99.0@sha256:6f343e8c70bb5a1419abe420ab89f83d644acfbadd9a87ac90fb0699f5ec121b \
    lint --config /cfg/redocly.yaml /spec/api/openapi.yaml || fail "redocly lint failed"
else
  grep -q '^openapi: 3\.1\.0$' api/openapi.yaml || fail "openapi version missing"
  grep -q '^info:' api/openapi.yaml || fail "info missing"
  grep -q '^paths:' api/openapi.yaml || fail "paths missing"
  grep -q '^components:' api/openapi.yaml || fail "components missing"
  grep -q 'operationId' api/openapi.yaml || fail "operationId missing from openapi.yaml"
  grep -q 'bearerAuth' api/openapi.yaml || fail "bearerAuth missing from openapi.yaml"
  printf '%s\n' "docker unavailable: openapi.yaml checked structurally; run on a host with docker for the full lint"
fi

printf '%s\n' "check-api ok"
