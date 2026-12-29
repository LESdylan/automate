# Automation runbook

Run the optional automation HTTP API and the `automation` Compose profile, and verify that the
backend keeps working when n8n is absent. The contract is [`api/openapi.yaml`](../../api/openapi.yaml);
the architecture is [n8n integration](../architecture/n8n.md). The backend holds all authoritative
state; n8n is a pull-based consumer that is never required for discovery, scheduling, matching,
deduplication, quota enforcement or essential notifications.

## Prerequisites

| Requirement | Needed for | Notes |
|---|---|---|
| `make`, `bash`, `curl`, `jq` | `make automation-smoke` | The smoke drives the published ports from the host |
| Docker Engine with the `docker compose` plugin | The `automation` profile, `make automation-smoke` | Compose v2 (`--profile`, `--wait`) |
| `JOBRADAR_API_TOKEN` | Every API call | A static bearer token; config validation refuses to start the API without it |
| `N8N_ENCRYPTION_KEY` | The n8n service only | Optional; when unset n8n generates a key and persists it in its own volume |

No AWS account is required. In AWS mode there is no persistent HTTP endpoint; n8n invokes the admin
Lambda with IAM credentials instead of this surface (see [AWS runbook](aws.md)).

## Enable the API

`serve` starts the API only when `http.enabled` is true. The listener defaults to `127.0.0.1`; the
container config listens on `0.0.0.0:8080` inside the container and Compose publishes it on
`127.0.0.1` only.

| Field | Default | Effect |
|---|---|---|
| `http.enabled` | `false` | Start the automation API alongside the ticker |
| `http.listen` | `127.0.0.1:8080` | Listener address |
| `http.token_env` | `JOBRADAR_API_TOKEN` | Environment variable that holds the bearer token |
| `http.max_body_bytes` | `262144` | Request body cap; larger bodies receive 413 |
| `http.max_query_bytes` | `8192` | Query string cap; larger queries receive 413 |
| `http.max_header_bytes` | `8192` | Header block cap; larger headers receive 413 |
| `http.max_in_flight` | `8` | Global in-flight cap; excess requests receive 429 with `Retry-After` |
| `http.auth_rate_limit` | `5` | Failed authentications per remote address per minute before 429 |
| `http.retry_after_seconds` | `30` | `Retry-After` value on 429 and 503 |
| `http.read_timeout_seconds` | `10` | Whole-request read timeout |
| `http.write_timeout_seconds` | `15` | Response write timeout |
| `http.idle_timeout_seconds` | `60` | Keep-alive idle timeout |
| `http.read_header_timeout_seconds` | `10` | Header read timeout |

The token is read only from the environment variable named by `http.token_env`; a `token` field in
the JSON file is rejected. Without a resolved token, or without the governor limits below, config
validation fails and the process does not start.

The size caps (256 KiB body, 8 KiB query, 8 KiB headers) are stated in the contract. The in-flight
cap reuses the global fetch concurrency of 8 (`defaultMaxConcurrency` in `internal/infrastructure/httpfetch`).
The timeouts, the auth rate limit and `retry_after_seconds` are self-imposed operational bounds
(see Open assumptions).

### Required governor limits

Every authenticated request except `getHealth` reserves through the governor and commits the actual
cost afterwards. The API therefore requires a monthly limit for each resource it meters:

| Resource | Limit | Formula | Source |
|---|---|---|---|
| `scheduler_invocations` | 14,000,000 | EventBridge Scheduler free invocations per month | https://aws.amazon.com/eventbridge/pricing/ |
| `http_requests` | 3,214,080 | 4,320 requests/hour × 24 h × 31 days | [ADR 0002](../adr/0002-one-bounded-tick-use-case-shared-by-every-runtime.md) tick capacity |
| `dynamodb_read_units` | 26,784,000 | 10 RCU × 86,400 s × 31 days | [ADR 0003](../adr/0003-dynamodb-single-table-fixed-provisioned-capacity-no-secondary-index.md) fixed capacity |
| `dynamodb_write_units` | 40,176,000 | 15 WCU × 86,400 s × 31 days | [ADR 0003](../adr/0003-dynamodb-single-table-fixed-provisioned-capacity-no-secondary-index.md) fixed capacity |

`4,320 requests/hour = 72 requests/tick × 60 ticks/hour`, and `72 = 2 requests/s/host × 3 hosts × 12 s`.
The read and write unit limits reuse the fixed provisioned capacity (10 RCU / 15 WCU); the unit
names are the governor's accounting units in every driver, not a claim that SQLite bills DynamoDB.
`configs/jobradar.automation.json` declares all four.

## Operations

| `operationId` | Method and path | Success | Cost reserved |
|---|---|---|---|
| `getHealth` | `GET /v1/health` | 200 | none |
| `listEvents` | `GET /v1/events` | 200 | `ceil(batch_bytes / 4096)` read units |
| `acknowledgeEvents` | `POST /v1/events/ack` | 200 | 1 read + 1 write |
| `listMatches` | `GET /v1/matches` | 200 | read units |
| `listApplications` | `GET /v1/applications` | 200 | read units |
| `recordApplicationStatus` | `POST /v1/applications/status` | 200 | 2 reads + 2 writes worst case |
| `ingestJobs` | `POST /v1/jobs` | 200 | 1 + N reads, N writes worst case |
| `proposeSourceCandidates` | `POST /v1/sources/candidates` | 202 | probe cost reserved, never fetched synchronously |
| `getStatus` | `GET /v1/status` | 200 | 1 read |
| `submitEnrichment` | `POST /v1/enrichment` | 200 | 1 read + 1 write |
| `requestRun` | `POST /v1/run` | 202 | the tick worst case, through the lease and governor |

Unknown paths return 404 and wrong methods return 405. Every operation requires the bearer token,
including `getHealth`, exactly as the contract states. The unauthenticated operational probes
`/healthz` and `/readyz` are served separately for the container healthcheck and `jobradar health`;
they are not part of the automation contract.

`utilization` in `getStatus` is `100 × used / limit` (percent). `cutoff` and `emergency_cutoff` are
`limit × basis_points / 10000`, with the default 9000 and 9500 basis points.

## Authentication and limits

The `Authorization: Bearer <token>` header is compared in constant time: both values are hashed with
SHA-256 and the digests compared with `crypto/subtle.ConstantTimeCompare`, so neither length nor
content leaks through timing. A missing or wrong token returns 401 with no detail. Failed
authentications are counted per remote address; after `http.auth_rate_limit` failures in a minute
the address receives 429 with `Retry-After` until the window rolls.

A global semaphore caps in-flight requests at `http.max_in_flight`; a request that cannot acquire a
slot receives 429 with `Retry-After` immediately. No handler performs an outbound network call:
source candidates are stored pending, and a run is accepted and executed asynchronously.

## Governance

Writes reserve the worst-case cost before any work and commit the actual cost afterwards. When the
system is paused, writes return 503; when the governor refuses, 429 with `Retry-After`. The refusal
is final for that run; there is no retry queue. No operation can resume the system, raise a limit or
skip a reservation. Reads fall back to the emergency reservation when paused so that a consumer can
still observe `system.paused` and drain the outbox.

`requestRun` checks the pause state, probes the `tick` lease (409 `lease_busy` when held) and
evaluates the worst-case tick cost (429 when refused, 503 when paused), then returns 202 with a
`run_id`. The tick itself runs asynchronously through the same lease, reservation, steps,
measurement and commit as a scheduled tick.

Inbound API requests and outbound tick fetches share the `http_requests` counter, so a scheduled
tick must reserve its worst-case outbound requests before fetching and commit the measured count
afterwards. The governor pauses the system on a reservation overrun (committed actual above the
reserved worst case), so the tick reserves the fetch client's token-bucket ceiling:
`provider hosts × (burst 4 + ceil(2 requests/s × tick deadline))`. With the 12 s deadline and three
ATS hosts this is `3 × (4 + 24) = 84`; the sustained ceiling behind the monthly limit is
`2 × 3 × 12 = 72` requests/tick (see [ADR 0002](../adr/0002-one-bounded-tick-use-case-shared-by-every-runtime.md)). The runtime sets the
fetch client's per-host rate and burst from the same constants it uses for this reservation, so the
bound and the throttle cannot drift apart.

## Events

`GET /v1/events?after=<cursor>&limit=<n>` returns up to `limit` events with id strictly greater than
`after`, in sortable id order. `next_cursor` is the last event id on a page that has more, and null
on the last page. `POST /v1/events/ack` advances the consumer cursor with optimistic concurrency;
re-acknowledging the same cursor is a no-op and an older cursor returns 409 `cursor_regression`.

An event id is `<UTC timestamp to nanoseconds>#<32 hex characters>`, where the suffix is the first
128 bits of the SHA-256 of the event idempotency key. The timestamp prefix keeps ids sortable; the
fixed-length suffix keeps every id at 57 characters, inside the contract's 128-character limit for
`id`, `after` and `next_cursor`, regardless of how long the idempotency key is. The full idempotency
key (up to 256 characters) travels in its own envelope field; the id is opaque to consumers.

The outbox is bounded whether or not anyone consumes it: TTL 7 days, cap 10000 items, oldest dropped
at the cap. A cursor that points into dropped history returns 409 `cursor_gap` with
`details.oldest_cursor`; the consumer resets to that cursor and rebuilds from current state.

## Quota events

The control step appends `quota.warning` when one resource reaches 50% of its limit and
`quota.critical` when it reaches 70%, counting projected use and open reservations. Each is appended
at most once per resource and period, also while paused. A failed append is logged as `quota events`,
does not fail the tick and is retried on the next one. The store remembers a key for 7 days, so a
process restarted later in the same month can report the same monthly level again. The key is the
same each time, and workflow `05-budget-alert.json` alerts once per key. The memory of what was
reported lives in the process: a long-running process stops after two refused appends per key, while
a process that starts fresh on every tick (the `tick` command, a cold Lambda start) spends one
refused conditional write per degraded resource on each such tick.

## Writes

Every write requires an `Idempotency-Key` header (1–256 characters). A replay with the same key and
payload returns the first result; the same key with a different payload returns 409
`idempotency_conflict`. Payloads are validated against the contract rules with hand-written
validation: every string is length-limited, enums and patterns are enforced, unknown JSON fields are
rejected, and all input is treated as untrusted.

An ingested posting goes through the same `normalize.Job`, `dedup.Classify` and `matching.Evaluate`
path as a fetched posting and is persisted with the same delta. The job record has no origin field,
so the origin is carried by the integration event: `correlation_id` is prefixed `automation/` and
the event idempotency key is derived from the job fact. A source candidate is stored
with `enabled: false`, state `pending` and `validation_result: pending`; it is never fetched
synchronously. Resubmitting a known source returns its current state.

| Source state | Meaning |
|---|---|
| `active`, `backoff`, `open`, `half_open`, `disabled` | Registered source; the state follows collection |
| `pending` | Candidate waiting for validation |
| `validated` | Candidate whose board answered; waits for an admin |
| `rejected` | Candidate refused by validation or by an admin |

When `source_discovery.enabled` is false, candidates stay `pending`: no step validates them. See
[source discovery](../architecture/source-discovery.md).

`submitEnrichment` applies job-scoped fields to an existing job and recomputes the match. The
enrichment key is `(job_id, model, schema_version)`: a repeat with the same fields returns
`status: skipped`, and a conflicting reuse returns 409 `already_enriched`.

The idempotency replay ledger and the enrichment ledger are bounded in-process caches (count and
age). Deterministic job ids and deterministic action ids keep the domain effects idempotent across a
restart; exact first-result replay is guaranteed within the replay window (see Open assumptions).

## Compose automation profile

| Service | Image | Published | Notes |
|---|---|---|---|
| `jobradar-automation` | `jobradar42:${JOBRADAR_IMAGE_TAG:-dev}` | `127.0.0.1:${JOBRADAR_HTTP_PORT:-8080}` | API enabled, SQLite, own volume |
| `mock-automation` | same | `127.0.0.1:${JOBRADAR_MOCK_PORT:-8081}` | Mock providers for local runs |
| `n8n` | `n8nio/n8n:3.7.6@sha256:159f0a34add1ebc16dfc788997f2c2d7efafc505527ce735564245520df7d7b4` | `127.0.0.1:${JOBRADAR_N8N_PORT:-5678}` | Own volume, workflows mounted read-only |

Both backend services reuse the binding container envelope: requests 50m CPU / 64Mi, limits
500m / 256Mi, one replica. n8n runs with self-imposed limits (1 CPU, 1 GiB, 256Mi reservation; see
Open assumptions). Everything is published on `127.0.0.1` only; there is no tunnel and no public
endpoint. The token reaches both the backend and n8n through `JOBRADAR_API_TOKEN`.

Compose interpolates the whole file before it filters by profile, so a `${VAR:?...}` guard on an
`automation` service would also abort `--profile development` and `--profile core` runs whenever the
variable is unset. The automation services therefore use `${JOBRADAR_API_TOKEN:-}` and
`${N8N_ENCRYPTION_KEY:-}` defaults, and the requirement is enforced where it belongs: config
validation refuses to start the API when `http.enabled` is true and the token variable is empty, so
`docker compose --profile automation up --wait` fails on an unhealthy container instead of silently
serving an unauthenticated API. Set `N8N_ENCRYPTION_KEY` to keep the n8n credential store stable
across volume recreation; when it is unset n8n generates a key and stores it in `n8n-data`.

`JOBRADAR_CONFIG` overrides the container config path (default
`/etc/jobradar/jobradar.automation.json`). The smoke uses it to select
`configs/jobradar.automation-smoke.json`, which points the providers at `mock-automation` and shortens
the tick to 2 s; the shipped `configs/jobradar.automation.json` keeps the real provider URLs and a
1 m tick.

```bash
export JOBRADAR_API_TOKEN="$(openssl rand -hex 32)"
export N8N_ENCRYPTION_KEY="$(openssl rand -hex 32)"
docker compose --profile automation up -d --build --wait
```

Import the workflows (read-only mount at `/workflows`):

```bash
docker compose --profile automation exec n8n \
  n8n import:workflow --separate --input=/workflows
```

Create the `jobradar-bearer` HTTP-header credential in n8n with header `Authorization` and value
`Bearer <JOBRADAR_API_TOKEN>`, then activate the workflows. The workflows read
`$env.JOBRADAR_BASE_URL`, which Compose sets to `http://jobradar-automation:8080`. n8n is under the
Sustainable Use License, which is not OSI-approved and restricts use to internal or non-commercial
purposes: https://github.com/n8n-io/n8n/blob/master/LICENSE.md

## Offline resilience and the smoke

`make automation-smoke` runs `scripts/smoke-automation.sh`. It starts the `automation` profile
without n8n, then:

1. Calls unauthenticated `/healthz` and authenticated `/v1/health`, and asserts 401 without a token.
2. Publishes a mock job and waits for a tick to match it through normalize, dedup and match.
3. Ingests a posting, pulls the `job.discovered` event after the cursor, acknowledges, and re-acks.
4. Replays the write with the same `Idempotency-Key` and asserts a byte-identical result.
5. With no consumer, registers a disabled source and ingests past the event cap while ticks run,
   then asserts the retained count equals 10000, a dropped cursor returns 409 `cursor_gap`, and a
   run is still accepted and ticks still complete.

The stack is always removed, including on failure. The smoke exports
`JOBRADAR_CONFIG=/etc/jobradar/jobradar.automation-smoke.json` so the backend polls the mock on a 2 s
tick instead of the real providers. The first sync of a source is a silent baseline by design, so the
first `job.discovered` events in the smoke come from the ingest write path; the cap is exceeded
through that bounded bulk write while ticks run with no consumer. The final `POST /v1/run` retries
while the scheduler lease is held (409 `lease_busy`) and fails on any other status, because a
scheduled tick may hold the lease at the instant the request arrives.

| Variable | Default | Effect |
|---|---|---|
| `JOBRADAR_SMOKE_POSTINGS` | `10100` | Postings ingested in the resilience phase; must exceed 10000 |
| `JOBRADAR_HTTP_PORT` | `18080` | Host port for the backend during the smoke |
| `JOBRADAR_MOCK_PORT` | `18081` | Host port for the mock during the smoke |

## Open assumptions

The following are self-imposed operational bounds, not verified external facts. Replace them with
measurements before relying on them in production.

1. HTTP timeouts (read 10 s, write 15 s, idle 60 s, header 10 s) and `retry_after_seconds` 30.
2. The failed-authentication rate limit of 5 per remote address per minute.
3. n8n resource limits (1 CPU, 1 GiB limit, 256Mi reservation).
4. The follow-up interval behind `needs_attention` (7 days in `applied` or `interview`).
5. The in-process idempotency replay window (24 h, 1024 keys) and enrichment ledger; exact
   first-result replay across a restart is not guaranteed, only idempotent domain effects.
6. The `http_requests` monthly limit reuses the outbound tick request ceiling for inbound API
   requests; inbound and outbound share one counter and one limit.
