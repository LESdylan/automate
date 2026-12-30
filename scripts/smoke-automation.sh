#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

command -v docker >/dev/null 2>&1 || { printf '%s\n' "docker is required" >&2; exit 1; }
command -v jq >/dev/null 2>&1 || { printf '%s\n' "jq is required" >&2; exit 1; }
command -v curl >/dev/null 2>&1 || { printf '%s\n' "curl is required" >&2; exit 1; }

project="jobradar-automation-smoke-$$"
export JOBRADAR_HTTP_PORT=18080
export JOBRADAR_MOCK_PORT=18081
export JOBRADAR_API_TOKEN="smoke-token-$$"
export JOBRADAR_TELEGRAM_TOKEN=""
export JOBRADAR_CONFIG=/etc/jobradar/jobradar.automation-smoke.json
export BUILDX_BUILDER=default

base="http://127.0.0.1:$JOBRADAR_HTTP_PORT"
mock="http://127.0.0.1:$JOBRADAR_MOCK_PORT"
postings="${JOBRADAR_SMOKE_POSTINGS:-10100}"
cap=10000

compose() { docker compose --project-name "$project" --profile automation "$@"; }
step() { printf '%s\n' "$*"; }
fail() { printf '%s\n' "$*" >&2; exit 1; }
teardown() { compose down -v --remove-orphans >/dev/null 2>&1 || true; }
trap teardown EXIT

api() {
  local method="$1" path="$2" body="${3:-}" key="${4:-smoke-$1-$2}"
  local args=(-sS --max-time 30 -X "$method" -H "Authorization: Bearer $JOBRADAR_API_TOKEN")
  if [[ "$method" = "POST" ]]; then
    args+=(-H "Content-Type: application/json" -H "Idempotency-Key: $key" --data "$body")
  fi
  curl "${args[@]}" "$base$path"
}

api_status() {
  local method="$1" path="$2" body="${3:-}" key="${4:-smoke-$1-$2}"
  local args=(-sS --max-time 30 -o /dev/null -w '%{http_code}' -X "$method" -H "Authorization: Bearer $JOBRADAR_API_TOKEN")
  if [[ "$method" = "POST" ]]; then
    args+=(-H "Content-Type: application/json" -H "Idempotency-Key: $key" --data "$body")
  fi
  curl "${args[@]}" "$base$path"
}

events_page() {
  local after="$1"
  curl -sS --max-time 30 -G -H "Authorization: Bearer $JOBRADAR_API_TOKEN" \
    --data-urlencode "limit=100" --data-urlencode "after=$after" "$base/v1/events"
}

count_events() {
  local after="" total=0 n body
  while :; do
    body="$(events_page "$after")"
    n="$(printf '%s' "$body" | jq '.events | length')"
    total=$((total + n))
    after="$(printf '%s' "$body" | jq -r '.next_cursor // empty')"
    [[ -z "$after" ]] && break
  done
  printf '%s' "$total"
}

wait_healthy() {
  local tries=0
  while [[ "$tries" -lt 90 ]]; do
    if curl -fsS --max-time 5 "$base/healthz" >/dev/null 2>&1; then
      return 0
    fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

wait_matches() {
  local tries=0 n
  while [[ "$tries" -lt 90 ]]; do
    n="$(api GET /v1/matches | jq '.matches | length')"
    if [[ "$n" -gt 0 ]]; then
      return 0
    fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

make_batch() {
  local start="$1" count="$2"
  jq -n --argjson start "$start" --argjson count "$count" '
    {source_id: "lever:archive", postings: [range($start; $start + $count) | {
      external_id: (. | tostring),
      title: ("Junior Go Engineer " + (. | tostring)),
      listing_url: ("https://archive.example/jobs/" + (. | tostring)),
      excerpt: "Build tools with Go."
    }]}'
}

step "1/7 start the automation profile without n8n, project $project"
compose up -d --build --wait --wait-timeout 240 jobradar-automation mock-automation || fail "stack did not become healthy"
wait_healthy || fail "backend never answered /healthz"

step "2/7 health: unauthenticated liveness and authenticated API health"
curl -fsS --max-time 10 "$base/healthz" | jq -e '.alive == true' >/dev/null || fail "liveness failed"
[[ "$(api_status GET /v1/health)" = 200 ]] || fail "authenticated health failed"
[[ "$(curl -sS --max-time 10 -o /dev/null -w '%{http_code}' "$base/v1/health")" = 401 ]] || fail "health without a token must be 401"

step "3/7 a mock job appears and goes through normalize, dedup and match"
curl -fsS --max-time 10 -X PUT -H "Content-Type: application/json" --data '{}' \
  "$mock/_mock/jobs/greenhouse/orbit/3" >/dev/null || fail "could not publish the mock job"
wait_matches || fail "no tick matched the mock board"

step "4/7 ingest a posting, pull events after the cursor, acknowledge"
ingest_body='{"source_id":"greenhouse:orbit","postings":[{"external_id":"smoke-1","title":"Junior Go Engineer","listing_url":"https://orbit.example/jobs/smoke-1","excerpt":"Build tools with Go."}]}'
first="$(api POST /v1/jobs "$ingest_body" smoke-ingest)"
printf '%s' "$first" | jq -e '.results[0].status == "created"' >/dev/null || fail "ingest did not create: $first"
event="$(events_page "" | jq -r '[.events[] | select(.type == "job.discovered")] | last | .id // empty')"
[[ -n "$event" ]] || fail "no job.discovered event after ingest"
ack="$(api POST /v1/events/ack "{\"consumer\":\"smoke\",\"after\":\"$event\"}" smoke-ack)"
printf '%s' "$ack" | jq -e --arg a "$event" '.after == $a' >/dev/null || fail "ack did not advance: $ack"
[[ "$(api_status POST /v1/events/ack "{\"consumer\":\"smoke\",\"after\":\"$event\"}" smoke-ack-2)" = 200 ]] || fail "re-ack must be a no-op"

step "5/7 replay the write with the same Idempotency-Key"
replay="$(api POST /v1/jobs "$ingest_body" smoke-ingest)"
[[ "$replay" = "$first" ]] || fail "replay differs: $replay vs $first"

step "6/7 offline resilience: no consumer, fill past the cap, ticks still complete"
api POST /v1/sources/candidates '{"candidates":[{"provider":"lever","token":"archive","company_name":"Archive"}]}' smoke-cand >/dev/null
first_event="$(events_page "" | jq -r '.events[0].id // empty')"
start=0
while [[ "$start" -lt "$postings" ]]; do
  count=50
  if [[ $((start + count)) -gt "$postings" ]]; then count=$((postings - start)); fi
  api POST /v1/jobs "$(make_batch "$start" "$count")" "bulk-$start" >/dev/null || fail "bulk ingest failed at $start"
  start=$((start + count))
done
retained="$(count_events)"
[[ "$retained" -eq "$cap" ]] || fail "retained events $retained, want the cap $cap"
gap_status="$(curl -sS --max-time 30 -o /dev/null -w '%{http_code}' -G -H "Authorization: Bearer $JOBRADAR_API_TOKEN" \
  --data-urlencode "after=$first_event" --data-urlencode "limit=10" "$base/v1/events")"
[[ "$gap_status" = 409 ]] || fail "a dropped cursor must answer 409, got $gap_status"
run_status=""
tries=0
while [[ "$tries" -lt 30 ]]; do
  run_status="$(api_status POST /v1/run '{"reason":"smoke"}' smoke-run)"
  [[ "$run_status" = 202 ]] && break
  [[ "$run_status" = 409 ]] || fail "run with a full store must be accepted, got $run_status"
  tries=$((tries + 1))
  sleep 1
done
[[ "$run_status" = 202 ]] || fail "run never accepted while the lease was free, last status $run_status"
tries=0
while [[ "$tries" -lt 30 ]]; do
  age="$(curl -fsS --max-time 5 "$base/readyz" | jq -r '.last_tick_age_seconds // empty')"
  if [[ -n "$age" ]] && jq -n --argjson a "$age" '$a < 10' >/dev/null; then break; fi
  tries=$((tries + 1))
  sleep 1
done
[[ "$tries" -lt 30 ]] || fail "ticks stopped completing with a full event store"

step "7/7 always remove the stack"
teardown
trap - EXIT
step "automation smoke ok"
