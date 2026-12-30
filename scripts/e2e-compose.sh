#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

project="jobradar-e2e-$$"
export JOBRADAR_HTTP_PORT=18082
export JOBRADAR_MOCK_PORT=18083
export BUILDX_BUILDER=default
export JOBRADAR_TELEGRAM_TOKEN=dev-token

work="$(mktemp -d)"
chmod 755 "$work"
mock="http://127.0.0.1:$JOBRADAR_MOCK_PORT"

compose() { docker compose --project-name "$project" -f compose.yaml -f "$work/override.yaml" --profile development "$@"; }
step() { printf '%s\n' "$*"; }
fail() { printf '%s\n' "$*" >&2; exit 1; }
teardown() { compose down -v --remove-orphans >/dev/null 2>&1 || true; rm -rf "$work"; }
trap teardown EXIT

cat > "$work/jobradar.json" <<'JSON'
{
  "storage": {"driver": "sqlite", "path": "/data/jobradar.db"},
  "tick": {"interval": "2s", "deadline": "12s", "lease_ttl": "1m"},
  "governor": {
    "limits": [
      {"resource": "scheduler_invocations", "period": "month", "class": "billing", "limit": 14000000, "cutoff_basis_points": 9000}
    ],
    "require_snapshot": false
  },
  "http": {"listen": "0.0.0.0:8080"},
  "providers": {
    "greenhouse": "http://mock:8081",
    "lever": "http://mock:8081",
    "ashby": "http://mock:8081",
    "allow_private_networks": true
  },
  "telegram": {
    "api_base_url": "http://mock:8081",
    "token_env": "JOBRADAR_TELEGRAM_TOKEN",
    "allowed_user_ids": [1001],
    "chat_id": 1001,
    "max_messages_per_tick": 10
  },
  "discovery": {
    "notify_threshold": 60,
    "max_sources": 20,
    "source_budget": "2s",
    "user_ids": ["u1"],
    "seeds": [{"provider": "greenhouse", "token": "orbit", "company_name": "Orbit Workshop", "priority": "high"}]
  },
  "candidate": {
    "user_id": "u1",
    "telegram_user_id": "1001",
    "chat_id": "1001",
    "enabled": true,
    "alerts_enabled": true,
    "threshold": 60,
    "accepted_seniority_levels": ["junior"]
  },
  "log": {"level": "info"}
}
JSON

cat > "$work/override.yaml" <<YAML
services:
  jobradar-dev:
    environment:
      JOBRADAR_CONFIG: /etc/jobradar-e2e/jobradar.json
      JOBRADAR_TELEGRAM_TOKEN: dev-token
    volumes:
      - $work:/etc/jobradar-e2e:ro
YAML

usage_value() {
  local resource="$1"
  compose exec -T jobradar-dev /jobradar admin usage |
    sed -n "s/.*\"Used\":{[^}]*\"$resource\":\([0-9]\{1,\}\).*/\1/p"
}

wait_counter() {
  local resource="$1" target="$2" tries="$3" value="" i=0
  while [[ "$i" -lt "$tries" ]]; do
    value="$(usage_value "$resource")"
    if [[ -n "$value" ]] && [[ "$value" -ge "$target" ]]; then
      printf '%s' "$value"
      return 0
    fi
    i=$((i + 1))
    sleep 1
  done
  return 1
}

sent_count() {
  local n
  n="$(curl -fsS --max-time 10 "$mock/_mock/sent" | grep -o '"method":"sendMessage"' | wc -l || true)"
  printf '%s' "${n:-0}"
}

chat_count() {
  local chat_id="$1" n
  n="$(curl -fsS --max-time 10 "$mock/_mock/sent" | grep -o "\"chat_id\":$chat_id" | wc -l || true)"
  printf '%s' "${n:-0}"
}

wait_messages() {
  local target="$1" tries="$2" n=0 i=0
  while [[ "$i" -lt "$tries" ]]; do
    n="$(sent_count)"
    if [[ "$n" -ge "$target" ]]; then
      printf '%s' "$n"
      return 0
    fi
    i=$((i + 1))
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

wait_paused() {
  local want="$1" tries=0 state=""
  while [[ "$tries" -lt 60 ]]; do
    state="$(compose exec -T jobradar-dev /jobradar admin status)"
    if printf '%s' "$state" | grep -q "\"Paused\":$want"; then
      return 0
    fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

send_update() {
  local update_id="$1" user_id="$2" text="$3"
  curl -fsS --max-time 10 -X POST "$mock/_mock/updates" -H 'Content-Type: application/json' \
    -d "{\"update_id\":$update_id,\"message\":{\"message_id\":$update_id,\"from\":{\"id\":$user_id},\"chat\":{\"id\":$user_id},\"text\":\"$text\"}}" >/dev/null
}

step "1/9 compose up --build --wait, profile development, project $project"
compose up -d --build --wait --wait-timeout 180 || fail "stack did not become healthy"

step "2/9 two ticks complete and the seeded baseline stays silent"
wait_counter scheduler_invocations 2 120 >/dev/null || fail "no tick completed"
[[ "$(sent_count)" = 0 ]] || fail "the silent baseline sent a notification"

step "3/9 publishing one new matching job through the mock control endpoint"
curl -fsS --max-time 10 -X PUT "$mock/_mock/jobs/greenhouse/orbit/3" -H 'Content-Type: application/json' -d '{}' >/dev/null ||
  fail "the mock did not accept the new job"

step "4/9 waiting for exactly one notification (high tier base interval is 5 minutes)"
wait_messages 1 420 >/dev/null || fail "no notification arrived within 420 s"
count="$(sent_count)"
[[ "$count" = 1 ]] || fail "expected exactly one message, got $count"

step "5/9 restart jobradar-dev and let several ticks pass"
before="$(usage_value scheduler_invocations)"
[[ -n "$before" ]] || fail "no invocation counter before the restart"
compose restart jobradar-dev
wait_healthy || fail "jobradar-dev did not become healthy after restart"
wait_counter scheduler_invocations "$((before + 5))" 90 >/dev/null || fail "ticks did not resume after restart"
count="$(sent_count)"
[[ "$count" = 1 ]] || fail "a delivered notification was resent after restart: $count messages"

step "6/9 /pause from the allowed user 1001"
send_update 100 1001 "/pause e2e" || fail "the mock did not accept the pause update"
wait_paused true || fail "the system is not paused after /pause"

step "7/9 /resume from the allowed user 1001"
send_update 101 1001 "/resume" || fail "the mock did not accept the resume update"
wait_paused false || fail "the system is still paused after /resume"

step "8/9 a command from user 2002 outside the allowlist"
invocations="$(usage_value scheduler_invocations)"
send_update 102 2002 "/help" || fail "the mock did not accept the unauthorized update"
wait_counter scheduler_invocations "$((invocations + 3))" 90 >/dev/null || fail "ticks did not pass after the unauthorized update"
replies="$(chat_count 2002)"
[[ "$replies" = 0 ]] || fail "an unauthorized user received $replies replies"

step "9/9 /sources confirms the baseline of the seeded board completed"
send_update 103 1001 "/sources" || fail "the mock did not accept the sources update"
tries=0
while [[ "$tries" -lt 60 ]]; do
  sent="$(curl -fsS --max-time 10 "$mock/_mock/sent")" || sent=""
  if grep -q 'baseline: complete' <<<"$sent"; then
    break
  fi
  tries=$((tries + 1))
  sleep 1
done
[[ "$tries" -lt 60 ]] || fail "the seeded board never reported a completed baseline"

step "e2e ok"
