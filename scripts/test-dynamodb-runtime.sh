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

image=amazon/dynamodb-local:3.3.2@sha256:6ada631ec7aa5fc83446855eb17233e3dad184fec47477e8140c6c569cfe0c86
container=$(docker run -d -p 127.0.0.1::8000 "$image" -jar DynamoDBLocal.jar -inMemory -sharedDb)
address=$(docker port "$container" 8000/tcp)
export DYNAMODB_ENDPOINT="http://127.0.0.1:${address##*:}"
attempt=0
until curl -s --max-time 1 -o /dev/null "$DYNAMODB_ENDPOINT"; do
  attempt=$((attempt + 1))
  if [[ $attempt -ge 600 ]]; then
    docker logs "$container" >&2
    exit 1
  fi
  sleep 0.05
done

go test -race -count=1 -v ./internal/runtime/... ./cmd/jobradar/... 2>&1 |
  awk '{ print } /--- SKIP:/ { skipped = 1 } END { exit skipped }'
