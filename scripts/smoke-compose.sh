#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

project="jobradar-smoke-$$"
export JOBRADAR_HTTP_PORT=18080
export JOBRADAR_MOCK_PORT=18081
export BUILDX_BUILDER=default

compose() { docker compose --project-name "$project" --profile development "$@"; }
step() { printf '%s\n' "$*"; }
fail() { printf '%s\n' "$*" >&2; exit 1; }
teardown() { compose down -v --remove-orphans >/dev/null 2>&1 || true; }
trap teardown EXIT

usage() {
  compose exec -T jobradar-dev /jobradar admin usage |
    sed -n 's/.*"Used":{[^}]*"scheduler_invocations":\([0-9]\{1,\}\).*/\1/p'
}

wait_usage() {
  local target="$1" value="" tries=0
  while [[ "$tries" -lt 60 ]]; do
    value="$(usage)"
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
  id="$(compose ps -aq jobradar-dev)"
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

step "1/6 compose up --build --wait, profile development, project $project"
compose up -d --build --wait --wait-timeout 180 || fail "stack did not become healthy"

step "2/6 health subcommand inside jobradar-dev"
compose exec -T jobradar-dev /jobradar health || fail "health subcommand failed"

step "3/6 waiting for governor consumption above zero"
recorded="$(wait_usage 0)" || fail "no tick consumed quota"

step "4/6 restart jobradar-dev, usage before restart $recorded"
compose restart jobradar-dev
wait_healthy || fail "jobradar-dev did not become healthy after restart"
after="$(usage)"
if [[ -z "$after" ]] || [[ "$after" -lt "$recorded" ]]; then
  fail "usage $after lost state, expected at least $recorded"
fi
grown="$(wait_usage "$after")" || fail "usage did not grow past $after after restart"

step "5/6 admin pause and resume, usage after restart $grown"
compose exec -T jobradar-dev /jobradar admin pause -reason smoke >/dev/null || fail "pause failed"
paused="$(compose exec -T jobradar-dev /jobradar admin status)"
printf '%s' "$paused" | grep -q '"Paused":true' || fail "status is not paused: $paused"
compose exec -T jobradar-dev /jobradar admin resume >/dev/null || fail "resume failed"
resumed="$(compose exec -T jobradar-dev /jobradar admin status)"
printf '%s' "$resumed" | grep -q '"Paused":false' || fail "status is still paused: $resumed"

step "6/6 non-root user, read-only root filesystem, mock Greenhouse list"
id="$(compose ps -aq jobradar-dev)"
[[ "$(docker inspect --format '{{.Config.User}}' "$id")" = "65532:65532" ]] || fail "container does not run as 65532:65532"
[[ "$(docker inspect --format '{{.HostConfig.ReadonlyRootfs}}' "$id")" = true ]] || fail "root filesystem is writable"
board="$(curl -fsS --max-time 10 "http://127.0.0.1:$JOBRADAR_MOCK_PORT/v1/boards/orbit/jobs?content=true")" || fail "mock did not answer"
printf '%s' "$board" | grep -q '"total":2' || fail "unexpected Greenhouse list: $board"

step "smoke ok"
