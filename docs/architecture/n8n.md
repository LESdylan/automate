# n8n integration

## Verified n8n licensing and infrastructure analysis

n8n is distributed under the Sustainable Use License 1.0. The two sentences that bind this project are quoted verbatim from the licence file:

> "You may use or modify the software only for your own internal business purposes or for non-commercial or personal use."

> "You may distribute the software or provide it to others only if you do so free of charge for non-commercial purposes."

The same file states that files whose names contain `.ee.` are under a separate enterprise license. The Sustainable Use License is a source-available license, not an OSI-approved open-source license. Source: https://github.com/n8n-io/n8n/blob/master/LICENSE.md

| Use | Permitted here | Reason |
|---|---|---|
| Self-hosting one instance for the candidate's own job search | Yes | Personal use, first quoted sentence |
| Self-hosting one instance for internal automation of a single organisation | Yes | "own internal business purposes", first quoted sentence |
| Modifying n8n for that internal use | Yes | "use or modify", first quoted sentence |
| Giving a copy away, free of charge, for a non-commercial purpose | Yes | Second quoted sentence |
| Offering the hosted workflow editor to outside customers | No | Providing it to others is granted only free of charge and for non-commercial purposes; a customer-facing hosted editor is outside that grant |
| Selling access, seats or hosted workflows | No | Outside both quoted sentences |
| Redistributing n8n as unrestricted OSI-approved open source | No | The licence is not OSI-approved |
| Enabling a feature implemented in a `.ee.` file | No | Those files carry a separate enterprise license that this project has not obtained |

Consequences for the repository: the project ships workflow JSON and configuration, never an n8n binary, image or source copy; the operator pulls the upstream image themselves. No `.ee.` feature is required by any workflow in `automation/n8n/workflows/`.

Corrections to the specification applied in this document:

| Specification statement | Correction |
|---|---|
| Section 19: "Verify n8n Community Edition licensing" | "Community Edition" names a distribution, not a licence grant. The applicable grant is the Sustainable Use License 1.0 quoted above |
| Section 18: n8n as an external automation layer | n8n is portfolio scope, built after the MVP, and optional in every deployment |
| Section 18: `source.discovered` | Emitted when a source candidate is validated or activated, by automatic source discovery (off by default, see [source discovery](source-discovery.md)) or by an explicit import |
| Section 19: `06-optional-ai-enrichment.json` | The workflow ships inactive. It is separate from the optional in-tick [AI stage](ai-stage.md) |
| Section 19: "Extract permitted job information" | Full descriptions are never stored. At most a 1 KB excerpt, a content hash and extracted fields |
| Section 18: "Do not assume an AWS Lambda has a persistent HTTP endpoint" | Confirmed as a design constraint: AWS mode uses IAM-authenticated invocation, not a public URL |

Infrastructure for the simple instance:

| Setting | Value | Reason |
|---|---|---|
| Replicas | 1 | SQLite-backed single instance; no distributed execution needed |
| Storage | One persistent volume for n8n state and credential encryption key | Losing the volume loses every stored credential |
| Queue mode | Disabled | Queue mode needs Redis and worker replicas; Redis is deferred and unproven need is not a reason to add cost |
| Execution engine | Workflows run in the main process | Follows from one replica and no queue mode |
| Workflow concurrency | Bounded, executions serialized | A burst of workflow runs must not starve the backend on the same host |
| Retries per workflow | At most 2, exponential backoff with full jitter | Same ceiling as the backend fetch engine |
| Execution data retention | Bounded and pruned; aligned with the 7-day event retention | Execution histories otherwise grow without limit |
| Editor network binding | `127.0.0.1` only in Docker Compose; ClusterIP plus port-forward in Kubernetes | The editor is an administrative interface and is never published |
| Default workflow state | Inactive | Production workflows stay disabled until configured and approved |
| Credentials | Referenced by credential name inside n8n | Exported workflow JSON carries no secret values |
| Resource requests and limits | Explicit, mandatory | See the unverified assumption below; no measured n8n envelope exists yet |
| AWS provisioning rights | None | n8n holds no IAM permission that creates or changes infrastructure |

The backend container envelope for scenarios A and B is requests 50m CPU / 64Mi and limits 500m / 256Mi with one replica. That envelope is a measured target for JobRadar42, not for n8n; reusing it for n8n is an unverified assumption listed below.

## n8n integration architecture

n8n is a consumer and a requester. It holds no authoritative domain state and implements no domain rule. Job discovery, scheduling, matching, deduplication, quota enforcement and essential Telegram notifications all run with n8n absent.

```mermaid
flowchart LR
  subgraph core["JobRadar42 backend"]
    TICK["Tick use case"]
    GOV["Resource governor"]
    API["Admin API, private network"]
    STORE[("Single table: jobs, outbox, events, cursors")]
  end
  N8N["n8n, one replica, optional"]
  ATS["Greenhouse, Lever, Ashby"]
  TG["Telegram Bot API"]
  TICK --> GOV
  GOV --> STORE
  TICK --> STORE
  TICK --> ATS
  TICK --> TG
  N8N -->|"pull: GET /v1/events?after=cursor"| API
  N8N -->|"push: bearer-authenticated commands"| API
  API --> GOV
  API --> STORE
```

In AWS mode there is no persistent HTTP endpoint. n8n reaches the backend through its AWS Lambda node, whose operation is invoking a function with AWS credentials (https://docs.n8n.io/integrations/builtin/app-nodes/n8n-nodes-base.awslambda/).

```mermaid
flowchart LR
  N8N["n8n, local or self-hosted"] -->|"AWS Lambda node, IAM credentials"| ADM["Admin Lambda"]
  SCH["EventBridge Scheduler, rate 1 minute"] --> TK["Tick Lambda"]
  ADM --> GOV["Resource governor"]
  TK --> GOV
  GOV --> DDB[("DynamoDB table jobradar")]
```

Integration mechanisms evaluated:

| Mechanism | Verdict | Reason |
|---|---|---|
| Event polling `GET /v1/events?after=<cursor>` | Adopted | Works from behind NAT, needs no inbound path to n8n, no public backend URL |
| Durable integration outbox | Adopted | `EVT` partition, TTL 7 days, cap 10,000 items |
| Delivery acknowledgements | Adopted | The consumer cursor lives in `SYS/CURSOR#<consumer>`; the backend never guesses what was delivered |
| Local REST API for inbound commands | Adopted | Four commands, bearer token, private network only |
| OpenAPI specification | Adopted | `api/openapi.yaml` is the contract; `tests/contracts` verifies payloads against `api/schemas/` |
| AWS IAM-authenticated invocation | Adopted for AWS mode | Least complex secure option where no HTTP endpoint exists |
| Supported n8n AWS integration mechanism | AWS Lambda node | Verified to exist; no other AWS node is assumed |
| Authenticated webhooks pushed to n8n | Rejected for the MVP | Requires a reachable n8n endpoint and a public or tunneled ingress; adds an attack surface for no benefit over polling |
| Public unauthenticated API | Rejected | Explicitly forbidden; a public endpoint also converts invocation abuse into spend |
| n8n reading the database directly | Rejected | Bypasses the governor and couples workflows to the storage schema |

Inbound commands. Paths and schemas are declared in `api/openapi.yaml`; this study fixes their semantics.

| Command | Effect | Governor interaction | Authorization |
|---|---|---|---|
| `ingest` | Submit normalized postings for an already registered source | Reserve HTTP and write cost, commit actual | Bearer token, private network; IAM in AWS mode |
| `source candidates` | Propose `(provider, board token)` pairs for validation | Reserve probe cost before any fetch | Bearer token; registration additionally needs human approval |
| `application status` | Record a state transition the candidate performed | Reserve one write | Bearer token; the transition is validated against the allowed state machine |
| `run` | Request one tick | Goes through the same scheduler lease and the same worst-case reservation as a scheduled tick | Bearer token; a refused reservation returns a refusal, not a queued retry |

No command has a path that skips `Reserve`. A refusal is a normal response: n8n records it and stops, it does not retry until it succeeds.

Delivery semantics are at-least-once. The cursor advances only after the workflow reports success, so a crash between the external effect and the acknowledgement repeats one batch. Consumers therefore deduplicate on `idempotency_key`.

## Automation event contracts

Envelope, identical for every event type:

| Field | Type | Rule |
|---|---|---|
| `id` | string | Sortable, monotonic, assigned by the backend; also the `EVT` sort key |
| `type` | string | One of the twelve types below |
| `schema_version` | integer | Starts at 1; a breaking payload change increments it and both versions are emitted during migration |
| `occurred_at` | string, RFC 3339 UTC | Read from the `Clock` port, never from a payload |
| `correlation_id` | string | The tick identifier; propagated into logs and into every event of that tick |
| `user_id` | string or null | Present only for user-scoped events |
| `idempotency_key` | string | Stable across retries of the same logical fact; consumers deduplicate on it |
| `payload` | object | Validated against `api/schemas/<type>.json` before the item is written |

Payloads carry extracted fields, a content hash and at most a 1 KB excerpt. A full job description is never stored and never emitted.

| Event type | Payload fields | `user_id` | Emitted in modes |
|---|---|---|---|
| `job.discovered` | `job_id`, `source_id`, `company_id`, `title`, `location`, `remote_policy`, `employment_type`, `canonical_url`, `content_hash`, `excerpt`, `published_at`, `published_at_verified`, `first_observed_at` | null | NORMAL, OPTIMIZED |
| `job.updated` | `job_id`, `source_id`, `changed_fields`, `content_hash`, `previous_content_hash`, `excerpt`, `last_observed_at` | null | NORMAL, OPTIMIZED |
| `job.matched` | `job_id`, `score`, `threshold`, `verdicts`, `matched_skills`, `missing_skills`, `explanation`, `notified` | required | NORMAL, OPTIMIZED |
| `job.expired` | `job_id`, `source_id`, `last_observed_at`, `reason`, `expired_at` | null | NORMAL, OPTIMIZED |
| `application.created` | `job_id`, `state`, `origin`, `changed_at`, `external_ref` | required | all except PAUSED |
| `application.status_changed` | `job_id`, `from`, `to`, `actor`, `changed_at`, `note` | required | all except PAUSED |
| `source.discovered` | `source_id`, `provider`, `token`, `origin`, `validation_result`, `state`, `proposed_by` | null | NORMAL, OPTIMIZED |
| `source.failed` | `source_id`, `provider`, `failure_kind`, `http_status`, `failure_count`, `state`, `polling_interval_seconds` | null | NORMAL, OPTIMIZED |
| `quota.warning` | `name`, `unit`, `period`, `used`, `claimed`, `limit`, `cutoff`, `utilization`, `forecast`, `mode` | null | all |
| `quota.critical` | `name`, `unit`, `period`, `used`, `claimed`, `limit`, `cutoff`, `utilization`, `forecast`, `mode`, `emergency_pool_remaining` | null | all |
| `system.paused` | `reason`, `actor`, `changed_at`, `mode`, `resume_command` | null | all |
| `system.resumed` | `reason`, `actor`, `changed_at`, `mode` | null | all |

When `job.matched` and `quota.*` are appended:

| Event type | Trigger | `idempotency_key` | Bound per tick |
|---|---|---|---|
| `job.matched` | A match that is not rejected is stored for the first time or its result changes, in discovery or in the optional AI step. Never for a job first seen during a silent baseline | `job.matched/<user>/<job>/<content hash>/<result digest>` | One per user and new or changed posting; in the AI step at most one per scanned match |
| `quota.warning` | The usage of one resource reaches the OPTIMIZED threshold | `quota.warning/<resource>/<period key>` | One per configured limit, shared with `quota.critical` |
| `quota.critical` | The usage of one resource reaches the RESTRICTED threshold, the first mode that stops non-essential work, or a worse one | `quota.critical/<resource>/<period key>` | See `quota.warning` |

The result digest covers the payload without `notified`, so the deterministic result and the AI result of the same content version are two events and a replay of either is one. `notified` is true when the match has a notification intent that has not failed or been withdrawn.

The quota level uses the governor thresholds on the same quantity, projected use plus open reservations, for that resource alone. `mode` in a quota payload is the mode that resource calls for; the operating mode can be worse because of another resource, stale provider data or a manual pause, and none of those is a quota event. The control step decides from the usage report it already reads. `utilization` is above 100 when `used` exceeds `limit`. `threshold` in a `job.matched` payload is the user's own threshold when they have one, otherwise `discovery.notify_threshold`. `correlation_id` is the source identifier for `job.matched` and the idempotency key for `quota.*`.

Field rules that come from verified provider limits:

| Field | Rule | Basis |
|---|---|---|
| `published_at` | Ashby: `publishedAt`. Greenhouse: unknown from the list endpoint, because `first_published` appears only on single-job retrieval. Lever: unknown, no timestamp field is documented. Null when unknown, never guessed | https://developers.ashbyhq.com/docs/public-job-posting-api, https://docs.greenhouse.io/job-board.html, https://github.com/lever/postings-api/blob/master/README.md |
| `published_at_verified` | False whenever `published_at` is null or comes from an undocumented field | Same sources |
| `job_id` | First 16 bytes, hex encoded, of `SHA-256(sourceID NUL externalID)`; 32 characters | Binding data model |
| `source_id` | `<provider>:<token>`, lowercased; token matches `^[A-Za-z0-9_-]{1,64}$` | Binding source model |
| Ashby `externalID` | `id` when present, otherwise derived from `jobUrl`; no `id` field is documented | https://developers.ashbyhq.com/docs/public-job-posting-api |
| `verdicts` | One entry per dimension with `result` of `compatible`, `incompatible` or `unknown` and a score in [0,1]; `unknown` scores 0.5 and is reported | Binding matching rules |
| `score`, `threshold` | Weighted sum x 100 with weights skills 30, seniority 25, geography 20, experience 15, languages 10; notification threshold 60 | Binding matching rules |

Example, `job.matched`. Every value below is synthetic test data, not an observed job or an observed time.

```json
{
  "id": "20260101000000.000000000#match/00000000000000000001",
  "type": "job.matched",
  "schema_version": 1,
  "occurred_at": "2026-01-01T00:00:00Z",
  "correlation_id": "tick-20260101000000",
  "user_id": "u_0001",
  "idempotency_key": "job.matched:u_0001:3f9a1c04b7e25d8a6c10f4b9e27d3a58:1",
  "payload": {
    "job_id": "3f9a1c04b7e25d8a6c10f4b9e27d3a58",
    "score": 77,
    "threshold": 60,
    "verdicts": {
      "category": { "result": "compatible", "score": 1, "evidence": "category backend is accepted" },
      "seniority": { "result": "compatible", "score": 0.9, "evidence": "job level senior is at or below accepted level senior" },
      "employment_type": { "result": "compatible", "score": 1, "evidence": "employment type full_time is accepted" },
      "geography": { "result": "unknown", "score": 0.5, "evidence": "no job location" },
      "skills": { "result": "compatible", "score": 0.8, "evidence": "matched 3 of 4 required and 0 of 0 preferred skills" },
      "experience": { "result": "compatible", "score": 0.7, "evidence": "required 5 years exceeds candidate 4 years by 1 within tolerance 2" },
      "languages": { "result": "compatible", "score": 1, "evidence": "required languages matched: english" }
    },
    "matched_skills": ["go", "sql", "linux"],
    "missing_skills": ["kubernetes"],
    "explanation": "Seniority and skills fit; geography could not be determined from the posting.",
    "notified": true
  }
}
```

Score check for that example, using the binding weights:

`0.8*30 + 0.9*25 + 0.5*20 + 0.7*15 + 1.0*10 = 24 + 22.5 + 10 + 10.5 + 10 = 77`

77 is at or above the notification threshold of 60, so `notified` is true. The `unknown` geography verdict contributes `0.5*20 = 10` rather than rejecting the job, because only a confirmed incompatibility on a dimension configured as hard rejects. Consumers read `score` as emitted and recompute nothing.

## Workflow deliverables

Seven workflow definitions live in `automation/n8n/workflows/`. All are exported inactive. Each is accompanied by an entry in `docs/automation/README.md` covering purpose, input and output schema, credential setup by credential name, retry limit, idempotency strategy, example payload, failure behaviour and resource cost.

| Workflow | Trigger | Backend calls | Idempotency strategy | Retry limit | Failure behaviour |
|---|---|---|---|---|---|
| `01-job-digest.json` | n8n schedule, daily; the weekly variant is a separate inactive definition | Pull `job.matched` with `listEvents` (`GET /v1/events?after=<cursor>`) and consumer name `digest`; `acknowledgeEvents` (`POST /v1/events/ack`) after the digest is sent | Cursor per period plus `idempotency_key`; the digest key is `(user_id, period)` and is remembered in n8n static data, so a re-run of the same period sends nothing new | 2, exponential backoff with full jitter | Cursor unchanged, events stay in the outbox, no partial digest is marked sent; essential Telegram notifications are unaffected |
| `02-email-job-ingestion.json` | Poll of one authorized mailbox; inactive by default | `ingestJobs` (`POST /v1/jobs`) for postings that map to an already registered `(provider, token)` source; otherwise `proposeSourceCandidates` (`POST /v1/sources/candidates`) | Backend job ID is deterministic, so re-submitting the same posting is a no-op; the mail `Message-ID` is sent as the idempotency key | 2 for transport errors, 0 for validation errors | Rejected mail is left for human review; a posting that maps to no registered source becomes a candidate, never an arbitrary URL source; nothing is ever applied to automatically |
| `03-application-tracker.json` | Poll of `application.created` and `application.status_changed` | `listEvents` and `acknowledgeEvents`; optional `recordApplicationStatus` (`POST /v1/applications/status`) when the candidate acts in the external tool | External row is upserted on `(user_id, job_id)`; the event `idempotency_key` prevents double application of a transition | 2 | Cursor unchanged; the upsert makes a repeated batch harmless; the backend remains the only authority on state |
| `04-source-discovery.json` | Manual run, or schedule over an explicitly permitted company list | `proposeSourceCandidates` (`POST /v1/sources/candidates`) for validation; registration is a separate human-approved step | `source_id` is `<provider>:<token>` lowercased, so re-importing a list is a no-op | 2 | Rejected rows are reported with their validation reason; accepted candidates stay `disabled` until approved; no automatic discovery is performed |
| `05-budget-alert.json` | Poll of `quota.warning`, `quota.critical`, `system.paused`, `system.resumed` | `listEvents` and `acknowledgeEvents` only | Alert key is the event `idempotency_key`: resource, period key and level for quota events, the state change for system events; one alert per key | 2 | Alerts are dropped after the retry limit and the cursor still advances, because a stale alert is worse than none; the workflow never calls `/resume` and never changes a limit |
| `06-optional-ai-enrichment.json` | Poll of `job.matched` above an explicit opt-in score; shipped inactive | `listEvents`; results returned through `submitEnrichment` (`POST /v1/enrichment`) as enrichment fields on an existing job | Enrichment key is `(job_id, model, schema_version)`; a job already enriched is skipped | 0 | Any refusal, cancellation or mode at RESTRICTED or worse ends the run immediately; deterministic matching is never blocked; no CV data leaves the backend without explicit authorization |
| `07-follow-up-reminders.json` | n8n schedule, daily | `listApplications` (`GET /v1/applications`), the authenticated read of the candidate's application list; the backend computes which applications need attention | Reminder key is `(user_id, job_id, state, day)`; at most one reminder per application per day | 2 | The day is skipped and retried on the next schedule; the workflow never contacts a recruiter and never sends mail to an employer |

Resource cost per run, expressed in the units the governor counts:

| Workflow | Backend reads | Backend writes | External calls | Governor resources reserved |
|---|---|---|---|---|
| `01-job-digest.json` | `ceil(batch_bytes / 4 KB)` read units per pull, one page at a time | 1 cursor write | 1 message to the secondary channel | database reads, database writes, notification |
| `02-email-job-ingestion.json` | 1 source lookup per posting | 1 write per changed posting, 0 per unchanged posting | 1 mailbox poll | HTTP requests, HTTP bytes, database writes |
| `03-application-tracker.json` | 1 events pull | 1 cursor write, plus 1 write per accepted transition | 1 spreadsheet upsert per event | database reads, database writes, external API call |
| `04-source-discovery.json` | 1 existing-source lookup per candidate | 1 write per accepted candidate | 1 probe per candidate, only after a reservation | HTTP requests, HTTP bytes, database writes |
| `05-budget-alert.json` | 1 events pull | 1 cursor write | 1 alert per state change | database reads, database writes, notification |
| `06-optional-ai-enrichment.json` | 1 events pull | 1 write per enriched job | 1 inference call per selected job | external API limit, database writes |
| `07-follow-up-reminders.json` | 1 application-list read | 0 | 1 reminder per due application | database reads, notification |

Two limits bound every workflow: the governor cutoff, and the per-tick fetch budget. A workflow that asks for more than the remaining capacity is refused, and the refusal is final for that run.

## Behaviour when n8n is offline

| Condition | System behaviour |
|---|---|
| n8n stopped, never started, or unreachable | Core discovery, matching, deduplication, quota enforcement and Telegram notifications continue unchanged; nothing in the tick waits on n8n |
| Events accumulate while n8n is down | They are appended to the `EVT` partition, TTL 7 days, hard cap 10,000 items |
| Cap reached | Oldest events are dropped to make room; the consumer cursor detects the gap and reports it instead of silently resuming |
| TTL reached | Items expire; TTL deletion is not immediate, so readers also filter by time |
| n8n returns an error | At most 2 retries with exponential backoff and full jitter, then the run ends; the cursor does not advance |
| n8n asks for work while the governor refuses | The command is refused; there is no queue that retries until capacity appears |
| Mode is RESTRICTED or worse | Non-essential event types are not appended at all, which shrinks the outbox instead of growing it |
| Mode is PAUSED | Only `quota.*` and `system.*` events are appended; the tick still polls Telegram so `/resume` works |
| n8n comes back | It resumes from its stored cursor; a gap is reported as a gap, and the digest is rebuilt from current backend state rather than from replayed history |

Which bound binds first is a formula, not a guess:

`events_per_day_at_equilibrium = cap / ttl_days = 10,000 / 7 = 1,428.6`

Below about 1,429 events per day the TTL removes items before the cap is reached. Above it the cap removes the oldest items first, and an offline consumer loses history. Neither case blocks the core pipeline.

Essential notifications never traverse n8n. They go from the tick to the `OUTBOX` partition to Telegram, at most 1 message per second per chat, capped per tick. The outbox is drained inside the tick whether or not n8n exists.

## Open assumptions

| Assumption | Status | Effect if wrong |
|---|---|---|
| n8n resource requests and limits can start from the backend envelope of 50m CPU / 64Mi requests and 500m / 256Mi limits | Unverified assumption | n8n is throttled or starves the backend on a shared host; measure before fixing a value |
| The concrete n8n settings names for execution concurrency, execution-data pruning and editor binding | Unverified assumption; not verified against n8n documentation | The binding requirements are unchanged, the configuration spelling must be confirmed at implementation time |
| The community image can be run without activating any `.ee.` feature | Unverified assumption | A workflow could depend on a feature under the separate enterprise license; the licence analysis above forbids that dependency |
| Real rate limits, ETag and Last-Modified support of Greenhouse, Lever and Ashby | Unverified assumption (facts.md item 7) | Probe and fetch cost per candidate is estimated, not measured |
| How fresh `GetFreeTierUsage` data is (assumed up to 24 h late); calls are free of charge ([AWS announcement, 2023-11-26](https://aws.amazon.com/about-aws/whats-new/2023/11/aws-free-tier-usage-getfreetierusage-api)) | Unverified assumption (facts.md item 4) | `quota.warning` and `quota.critical` payloads may report stale utilization; the governor already caps the mode when provider data is older than 36 h |
| NetworkPolicy enforcement by kind's default CNI | Unverified assumption (facts.md item 9) | The private-network guarantee for the admin API in Kubernetes must be tested with a compatible CNI; kind ships kindnetd and allows `disableDefaultCNI: true` (https://kind.sigs.k8s.io/docs/user/configuration/) |
| Average job-board response size (assumed 150 KB) and fetch latency (assumed 400 ms) | Unverified assumption (facts.md item 10) | The read-unit and reservation formulas above take measured bytes at runtime; only the planning estimates move |
| Whether a commercial n8n licence exists that would permit a customer-facing editor | Unverified assumption; not researched | None for this project: the customer-facing case is out of scope regardless |
