#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

command -v docker >/dev/null 2>&1 || { printf '%s\n' "docker is required" >&2; exit 1; }
command -v jq >/dev/null 2>&1 || { printf '%s\n' "jq is required" >&2; exit 1; }
command -v curl >/dev/null 2>&1 || { printf '%s\n' "curl is required" >&2; exit 1; }

project="jobradar-ai-smoke-$$-$RANDOM"
work="$(mktemp -d)"
export JOBRADAR_API_TOKEN="smoke-token-$$"
export JOBRADAR_TELEGRAM_TOKEN="123456:mock-token"
export BUILDX_BUILDER=default

compose() { docker compose --project-name "$project" -f compose.yaml -f "$work/override.yaml" --profile ai-test "$@"; }
step() { printf '%s\n' "$*"; }
fail() { printf '%s\n' "$*" >&2; exit 1; }
teardown() {
  if [[ -f "$work/override.yaml" ]]; then compose down -v --remove-orphans >/dev/null 2>&1 || true; fi
  rm -rf "$work"
}
trap teardown EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

port_free() {
  local port="$1"
  if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then return 1; fi
  if docker ps --format '{{.Ports}}' 2>/dev/null | grep -q ":$port->"; then return 1; fi
  return 0
}

free_port() {
  local port tries=0
  while [[ "$tries" -lt 64 ]]; do
    port=$((20000 + RANDOM % 20000))
    if port_free "$port" && ! printf '%s\n' "$@" | grep -Fxq "$port"; then
      printf '%s' "$port"
      return 0
    fi
    tries=$((tries + 1))
  done
  return 1
}

free_subnet() {
  local taken subnet tries=0
  taken="$(docker network ls -q | xargs -r docker network inspect --format '{{range .IPAM.Config}}{{.Subnet}} {{end}}' 2>/dev/null || true)"
  while [[ "$tries" -lt 64 ]]; do
    subnet="10.$((128 + RANDOM % 120)).$((RANDOM % 255)).0/24"
    if ! grep -Fq "$subnet" <<<"$taken"; then printf '%s' "$subnet"; return 0; fi
    tries=$((tries + 1))
  done
  return 1
}

http_port="$(free_port)" || fail "no free host port for the API"
mock_port="$(free_port "$http_port")" || fail "no free host port for the mock"
metrics_port="$(free_port "$http_port" "$mock_port")" || fail "no free host port for the metrics listener"
subnet="$(free_subnet)" || fail "no free subnet for the analyzer network"
analyzer_ip="${subnet%.0/24}.10"
export JOBRADAR_AI_HTTP_PORT="$http_port"
export JOBRADAR_AI_MOCK_PORT="$mock_port"
export JOBRADAR_AI_METRICS_PORT="$metrics_port"
export JOBRADAR_AI_TEST_SUBNET="$subnet"
export JOBRADAR_AI_TEST_ANALYZER_IP="$analyzer_ip"

base="http://127.0.0.1:$http_port"
mock="http://127.0.0.1:$mock_port"
metrics="http://127.0.0.1:$metrics_port"

cat > "$work/override.yaml" <<YAML
services:
  jobradar-ai-test:
    environment:
      JOBRADAR_AI_BASE_URL: http://$analyzer_ip:8081
YAML

api() {
  local method="$1" path="$2" body="${3:-}" key="${4:-smoke-$1-$2}"
  local args=(-sS --max-time 30 -X "$method" -H "Authorization: Bearer $JOBRADAR_API_TOKEN")
  if [[ "$method" = "POST" ]]; then
    args+=(-H "Content-Type: application/json" -H "Idempotency-Key: $key" --data "$body")
  fi
  curl "${args[@]}" "$base$path"
}

analyses() {
  local outcome="$1"
  compose logs --no-color jobradar-ai-test 2>/dev/null | grep '"msg":"ai analysis"' | grep -c "\"outcome\":\"$outcome\"" || true
}

completed_ticks() {
  curl -fsS --max-time 10 "$metrics/metrics" | sed -n 's/^jobradar_ticks_total{outcome="completed"} \([0-9][0-9]*\)$/\1/p' || true
}

sent_count() {
  curl -fsS --max-time 10 "$mock/_mock/sent" | jq '[.[] | select(.method == "sendMessage")] | length'
}

match_json() {
  local job_id="$1"
  api GET "/v1/matches?user_id=u1&limit=100" | jq -c --arg j "$job_id" '.matches[] | select(.job_id == $j)' || true
}

wait_match() {
  local id="$1" tries=0 found
  while [[ "$tries" -lt 30 ]]; do
    found="$(match_json "$id")"
    if [[ -n "$found" ]]; then printf '%s' "$found"; return 0; fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

wait_enriched() {
  local id="$1" tries=0 found
  while [[ "$tries" -lt 30 ]]; do
    found="$(match_json "$id")"
    if [[ -n "$found" ]] && printf '%s' "$found" | jq -e '.score >= 60 and (.explanation | contains("ai mock-model"))' >/dev/null 2>&1; then
      printf '%s' "$found"
      return 0
    fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

wait_healthy() {
  local tries=0
  while [[ "$tries" -lt 90 ]]; do
    if curl -fsS --max-time 5 "$base/healthz" >/dev/null 2>&1; then return 0; fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

wait_ticks() {
  local target="$1" tries=0 now
  while [[ "$tries" -lt 90 ]]; do
    now="$(completed_ticks)"
    if [[ -n "$now" ]] && [[ "$now" -ge "$target" ]]; then return 0; fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

wait_analysis() {
  local outcome="$1" target="$2" tries=0 now
  while [[ "$tries" -lt 90 ]]; do
    now="$(analyses "$outcome")"
    if [[ "$now" -ge "$target" ]]; then return 0; fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

ingest() {
  local id="$1" place="$2" body
  body="$(jq -n --arg id "$id" --arg place "$place" '{
    source_id: "greenhouse:orbit",
    postings: [{
      external_id: $id,
      title: "Junior Go Engineer",
      listing_url: ("https://orbit.example/jobs/orbit/" + $id),
      excerpt: "Build navigation tools for Orbit Workshop.",
      locations: [$place],
      language: "en"
    }]
  }')"
  api POST /v1/jobs "$body" "smoke-ingest-$id" | jq -r '.results[0].job_id'
}

inject_failures() {
  local count="$1" i=0
  while [[ "$i" -lt "$count" ]]; do
    curl -fsS --max-time 10 -X POST -H "Content-Type: application/json" \
      --data '{"path":"/api/generate","status":500}' "$mock/_mock/failures" >/dev/null || return 1
    i=$((i + 1))
  done
}

step "1/7 start the ai-test profile against the mock analyzer, project $project, ports $http_port/$mock_port/$metrics_port, subnet $subnet"
compose up -d --build --wait --wait-timeout 240 jobradar-ai-test mock-ai || fail "stack did not become healthy"
wait_healthy || fail "backend never answered /healthz"

step "2/7 the metrics listener is separate, unauthenticated and serves only /metrics"
curl -fsS --max-time 10 "$metrics/metrics" | grep -q 'jobradar_ticks_total' || fail "no metrics exposition"
[[ "$(curl -sS --max-time 10 -o /dev/null -w '%{http_code}' "$metrics/healthz")" = 404 ]] || fail "the metrics listener serves more than /metrics"
[[ "$(curl -sS --max-time 10 -o /dev/null -w '%{http_code}' "$base/metrics")" = 401 ]] || fail "the automation API must not serve /metrics"

step "3/7 one ambiguous posting reaches the mock exactly once"
first="$(ingest 900 Remote)"
[[ -n "$first" ]] || fail "the posting was not ingested"
wait_analysis ok 1 || fail "no analysis request reached the mock"
[[ "$(analyses ok)" = 1 ]] || fail "analysis requests = $(analyses ok), want exactly one"
enriched="$(wait_enriched "$first")" || fail "the match was not enriched"
printf '%s' "$enriched" | jq -e '.score >= 60 and (.explanation | contains("ai mock-model"))' >/dev/null || fail "the match was not enriched: $enriched"
[[ "$(sent_count)" = 1 ]] || fail "the raised decision sent $(sent_count) notifications, want one"

step "4/7 a second tick reuses the cache"
before="$(completed_ticks)"
[[ -n "$before" ]] || fail "no completed tick counter before the cache check"
wait_ticks "$((before + 2))" || fail "ticks stopped completing"
[[ "$(analyses ok)" = 1 ]] || fail "an unchanged description was analysed again"
[[ "$(sent_count)" = 1 ]] || fail "the cached tick sent another notification"

step "5/7 the mock answers with an error"
inject_failures 30 || fail "could not inject the analyzer failure"
ticks_before="$(completed_ticks)"
[[ -n "$ticks_before" ]] || fail "no completed tick counter before the failure check"
second="$(ingest 901 'Remote EU')"
[[ -n "$second" ]] || fail "the second posting was not ingested"
deterministic="$(wait_match "$second")" || fail "the second match never appeared"
printf '%s' "$deterministic" | jq -e '.score < 60 and (.explanation | contains("ai ") | not)' >/dev/null || fail "the second match is not deterministic: $deterministic"
unknown="$(printf '%s' "$deterministic" | jq '[.verdicts[] | select(.result == "unknown")] | length')"
[[ "$unknown" -ge 2 ]] || fail "the second match is outside the ambiguous band: $unknown unknown dimensions"
baseline="$(printf '%s' "$deterministic" | jq -r '.score')"

step "6/7 the tick completes and the notification decision stays deterministic"
errors_before="$(analyses error)"
wait_analysis error "$((errors_before + 1))" || fail "the failing analyzer was never called"
wait_ticks "$((ticks_before + 2))" || fail "the tick did not complete after the analyzer failure"
after="$(match_json "$second")"
[[ "$(printf '%s' "$after" | jq -r '.score')" = "$baseline" ]] || fail "the failure changed the score: $after"
printf '%s' "$after" | jq -e '.explanation | contains("ai ") | not' >/dev/null || fail "the failure enriched the match: $after"
[[ "$(sent_count)" = 1 ]] || fail "the failure changed the notification decision"
curl -fsS --max-time 10 "$metrics/metrics" | grep -q 'jobradar_ticks_total{outcome="failed"} 0' || fail "a tick failed"
printf '%s' "$enriched" | jq -e --argjson b "$baseline" '.score > $b' >/dev/null || fail "the analysis did not raise the deterministic score"

step "7/7 always remove the stack"
teardown
trap - EXIT INT TERM
step "ai smoke ok"
