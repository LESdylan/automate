#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

project="jobradar-emulation-$$"
export JOBRADAR_HTTP_PORT=18080
export JOBRADAR_MOCK_PORT=18081
export JOBRADAR_DYNAMODB_PORT=18000
export BUILDX_BUILDER=default

compose() { docker compose --project-name "$project" --profile aws-emulation "$@"; }
step() { printf '%s\n' "$*"; }
fail() { printf '%s\n' "$*" >&2; exit 1; }
teardown() { compose down -v --remove-orphans >/dev/null 2>&1 || true; }
trap teardown EXIT

usage() { compose exec -T jobradar-aws /jobradar admin usage; }

used() {
  local resource="$1"
  usage | sed -n 's/.*"Used":{[^}]*"'"$resource"'":\([0-9]\{1,\}\).*/\1/p'
}

wait_used() {
  local resource="$1" target="$2" value="" tries=0
  while [[ "$tries" -lt 60 ]]; do
    value="$(used "$resource")"
    if [[ -n "$value" ]] && [[ "$value" -gt "$target" ]]; then
      printf '%s' "$value"
      return 0
    fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

wait_healthy() {
  local id status tries=0
  id="$(compose ps -aq jobradar-aws)"
  while [[ "$tries" -lt 60 ]]; do
    status="$(docker inspect --format '{{.State.Health.Status}}' "$id")"
    if [[ "$status" = healthy ]]; then
      return 0
    fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

wait_init() {
  local id state tries=0
  id="$(compose ps -aq jobradar-aws-init)"
  while [[ "$tries" -lt 120 ]]; do
    state="$(docker inspect --format '{{.State.Status}} {{.State.ExitCode}}' "$id")"
    if [[ "$state" = "exited 0" ]]; then
      return 0
    fi
    if [[ "${state%% *}" = exited ]]; then
      docker logs "$id" >&2
      return 1
    fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

step "1/7 compose up DynamoDB Local, mock and the create-table one-shot, project $project"
compose up -d --build dynamodb-local mock-aws jobradar-aws-init || fail "emulation dependencies did not start"

step "2/7 jobradar admin create-table through the binary"
wait_init || fail "create-table did not complete"

step "3/7 compose up the application with the dynamodb driver"
compose up -d --build --wait --wait-timeout 180 jobradar-aws || fail "application did not become healthy"

step "4/7 waiting for ticks to consume quota and capacity"
recorded="$(wait_used scheduler_invocations 0)" || fail "no tick consumed quota"
reads="$(wait_used dynamodb_read_units 0)" || fail "no consumed read units reported"
writes="$(wait_used dynamodb_write_units 0)" || fail "no consumed write units reported"
step "    scheduler_invocations=$recorded dynamodb_read_units=$reads dynamodb_write_units=$writes"

step "5/7 restart keeps state"
compose restart jobradar-aws
wait_healthy || fail "application did not become healthy after restart"
after="$(used scheduler_invocations)"
if [[ -z "$after" ]] || [[ "$after" -lt "$recorded" ]]; then
  fail "usage $after lost state, expected at least $recorded"
fi
grown="$(wait_used scheduler_invocations "$after")" || fail "usage did not grow past $after after restart"

step "6/7 admin pause and resume, usage after restart $grown"
compose exec -T jobradar-aws /jobradar admin pause -reason emulation-smoke >/dev/null || fail "pause failed"
paused="$(compose exec -T jobradar-aws /jobradar admin status)"
printf '%s' "$paused" | grep -q '"Paused":true' || fail "status is not paused: $paused"
compose exec -T jobradar-aws /jobradar admin resume >/dev/null || fail "resume failed"
resumed="$(compose exec -T jobradar-aws /jobradar admin status)"
printf '%s' "$resumed" | grep -q '"Paused":false' || fail "status is still paused: $resumed"

step "7/7 one bounded tick summary reports consumed capacity above zero"
logs="$(compose logs --no-color jobradar-aws)"
grep -Eq '"dynamodb_write_units":[1-9]' <<<"$logs" || fail "no tick summary reported consumed write units"
grep -Eq '"dynamodb_read_units":[1-9]' <<<"$logs" || fail "no tick summary reported consumed read units"

step "emulation smoke ok"
