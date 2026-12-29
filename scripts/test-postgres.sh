#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

tools=${TOOLS:-$PWD/.tools}
if [[ -z ${TOOLS:-} ]] && common_dir=$(git rev-parse --path-format=absolute --git-common-dir 2>/dev/null); then
  tools="$(dirname "$common_dir")/.tools"
fi
if [[ -x "$tools/go/bin/go" ]]; then
  export PATH="$tools/go/bin:$PATH"
  export GOPATH="$tools/gopath"
  export GOCACHE="$tools/gocache"
  export GOTOOLCHAIN=local
fi
if ! command -v go >/dev/null; then
  echo 'Go is missing. Run make init or set TOOLS to the toolchain directory.' >&2
  exit 1
fi

container=
cleanup() {
  if [[ -n "$container" ]]; then
    docker container remove --force "$container" >/dev/null
  fi
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP

image=postgres:17.12-alpine@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325
password=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
container=$(docker run -d -p 127.0.0.1::5432 \
  --tmpfs /var/lib/postgresql/data:rw,noexec,nosuid,size=256m \
  -e POSTGRES_USER=jobradar -e POSTGRES_PASSWORD="$password" -e POSTGRES_DB=jobradar "$image")
address=$(docker port "$container" 5432/tcp)
export POSTGRES_DSN="postgres://jobradar:$password@$address/jobradar?sslmode=disable"
attempt=0
until docker exec "$container" pg_isready -h 127.0.0.1 -p 5432 -U jobradar -d jobradar -q; do
  attempt=$((attempt + 1))
  if [[ $attempt -ge 600 ]]; then
    docker logs "$container" >&2
    exit 1
  fi
  sleep 0.05
done

go test -race -count=1 -v ./internal/infrastructure/postgres/... 2>&1 |
  awk '{ print } /--- SKIP:/ { skipped = 1 } END { exit skipped }'

go test -race -count=1 -v -run 'TestCandidateProfileUpdate' ./internal/runtime/ 2>&1 |
  awk '{ print } /--- SKIP:/ { skipped = 1 } END { exit skipped }'
