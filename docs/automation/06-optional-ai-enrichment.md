# 06-optional-ai-enrichment

Source: [`automation/n8n/workflows/06-optional-ai-enrichment.json`](../../automation/n8n/workflows/06-optional-ai-enrichment.json).
Contract: [`api/openapi.yaml`](../../api/openapi.yaml). See the [folder README](README.md) for import,
activation, environment variables and the licence note.

## Purpose

Optional, explicitly opt-in enrichment of high-scoring matches. The workflow asks an approved inference
endpoint for job-scoped fields and submits them to the backend. It ships inactive; the
deterministic matching path never depends on it. It is separate from the in-tick
[AI stage](../architecture/ai-stage.md).

The inference request body is `{job_id, score, threshold}`. No candidate profile field, no CV and no
excerpt leaves the backend through this workflow.

## Trigger

| Node | Type | Setting in the file |
|---|---|---|
| `Manual trigger` | `n8n-nodes-base.manualTrigger` 1 | no parameters |

There is no schedule node in the file. Two gates run before any request:

| Gate | Condition in `Check opt-in` or `Check status` | Result |
|---|---|---|
| Opt-in | `$env.JOBRADAR_AI_OPT_IN !== 'true'` | stop, reason `JOBRADAR_AI_OPT_IN is not true` |
| Endpoint | `!$env.JOBRADAR_AI_ENDPOINT` | stop, reason `JOBRADAR_AI_ENDPOINT is not set` |
| Status read | `statusCode !== 200` | stop, reason `status <code>` |
| Mode | `body.paused === true` or `body.mode` in `RESTRICTED`, `CRITICAL`, `PAUSED` | stop, reason `mode <mode>` |

## API operations

| Node | Method and path | `operationId` | Notes |
|---|---|---|---|
| `Read status` | `GET {{ $env.JOBRADAR_BASE_URL }}/v1/status` | `getStatus` | no query parameters |
| `Pull events` | `GET {{ $env.JOBRADAR_BASE_URL }}/v1/events` | `listEvents` | Query `after={{ $json.after }}`, `limit={{ $json.limit }}`; `Prepare pull` sets `limit: 100` |
| `Submit enrichment` | `POST {{ $env.JOBRADAR_BASE_URL }}/v1/enrichment` | `submitEnrichment` | Body `{job_id, model, schema_version: 1, fields}`; header `Idempotency-Key: enrichment:<job_id>:<model>:1` |

`Call inference` is not a backend operation: it posts to `{{ $env.JOBRADAR_AI_ENDPOINT }}` with the
`jobradar-ai` credential and a 15000 ms timeout.

The file pulls one page. There is no pagination loop and no `acknowledgeEvents` node; the cursor lives
only in workflow static data.

`Classify pull` selects an event when `type` is `job.matched`, `payload.score` is at least
`sd.ai_min_score`, and the key `payload.job_id + ':' + sd.ai_model + ':1'` is not already in
`sd.enriched`. `Split jobs` uses `batchSize: 1`. Any stop condition ends the whole run at `Stopped`,
not just the current job.

## Input and output schema

| Direction | Schema |
|---|---|
| `getStatus` response | `components.schemas.StatusReport` — `mode`, `paused`, `manual_pause`, optional `reason`, `actor`, `changed_at`, `resources[]` of `ResourceStatus` |
| `listEvents` response | `components.schemas.EventPage` |
| Selected event | [`api/schemas/job.matched.json`](../../api/schemas/job.matched.json), example [`api/examples/job.matched.json`](../../api/examples/job.matched.json) |
| `submitEnrichment` request | `components.schemas.EnrichmentRequest` — `job_id` matching `^[0-9a-f]{32}$`, `model` (1..128), `schema_version` ≥ 1, `fields` |
| `fields` | `components.schemas.EnrichmentFields`, `minProperties: 1`, job-scoped only: `title`, `seniority`, `employment_type`, `remote_policy`, `required_skills`, `preferred_skills`, `experience_min_years`, `experience_max_years`, `languages`, `location` |
| `submitEnrichment` response | `components.schemas.EnrichmentResult` — `job_id`, `status` in `applied, skipped, rejected`, `reason` |
| Errors | `components.schemas.Error` |

`Check inference` requires the inference response body to contain an object named `fields`; anything
else stops the run with reason `inference returned no fields`. That object is forwarded unchanged as
the `fields` member of the enrichment request, so the backend validates it against `EnrichmentFields`.

## Credential setup

| Credential name | Type | Used by |
|---|---|---|
| `jobradar-bearer` | `httpHeaderAuth` | `Read status`, `Pull events`, `Submit enrichment`. Header `Authorization`, value `Bearer <token>` |
| `jobradar-ai` | `httpHeaderAuth` | `Call inference`. Authorization header of the approved inference endpoint |

| Variable | Used by | Fallback in the file |
|---|---|---|
| `JOBRADAR_BASE_URL` | the three backend nodes | none |
| `JOBRADAR_AI_OPT_IN` | `Check opt-in` | none, the run stops |
| `JOBRADAR_AI_ENDPOINT` | `Check opt-in`, `Call inference` | none, the run stops |
| `JOBRADAR_AI_MIN_SCORE` | `Check opt-in`, parsed with `parseInt` | `'80'` |
| `JOBRADAR_AI_MODEL` | `Check opt-in`, enrichment key and request body | `'approved-free-model'` |

Use only an inference endpoint that has been explicitly approved. The endpoint value is configuration,
not a fact about any provider; no endpoint, price or quota is asserted here.

## Retry limits

| Node | `retryOnFail` | `maxTries` | `waitBetweenTries` | `options.timeout` |
|---|---|---|---|---|
| `Read status` | `false` | 1 | not set | 10000 ms |
| `Pull events` | `false` | 1 | not set | 10000 ms |
| `Call inference` | `false` | 1 | not set | 15000 ms |
| `Submit enrichment` | `false` | 1 | not set | 10000 ms |

One attempt per node, no retries. This is the only workflow in the folder with `retryOnFail: false`.
All four nodes set `onError: continueRegularOutput` and `alwaysOutputData: true`, and all four set
`fullResponse: true` and `neverError: true`, so a failure or a non-2xx status reaches the next Code node
as data and stops the run there.

## Idempotency strategy

| Mechanism | Implementation in the file |
|---|---|
| Enrichment key | `payload.job_id + ':' + sd.ai_model + ':1'`, that is `(job_id, model, schema_version)` |
| Skip already enriched | `Classify pull` drops a selected event whose key is in `sd.enriched` |
| Key commit | `sd.enriched[key]` is set in `Check enrichment` only on a 2xx response |
| Write key | `Idempotency-Key: enrichment:<job_id>:<model>:1`. `api/openapi.yaml` states that a job already enriched with that key is skipped, and declares 409 `already_enriched` |
| Cursor commit | `sd.enrichment_cursor` is written only in `Advance cursor`, reached when the page selected nothing or after `Split jobs` finished the batch |
| No acknowledgement | The workflow never calls `acknowledgeEvents`, so it does not move a backend consumer cursor |

## Example request and response

`submitEnrichment` request body, copied from `api/openapi.yaml`, example `oneJob`:

```json
{
  "job_id": "3f9a1c04b7e25d8a6c10f4b9e27d3a58",
  "model": "approved-free-model",
  "schema_version": 1,
  "fields": {
    "seniority": "senior",
    "required_skills": ["go", "sql", "linux", "kubernetes"]
  }
}
```

`submitEnrichment` 200 response, copied from `api/openapi.yaml`, example `applied`:

```json
{
  "job_id": "3f9a1c04b7e25d8a6c10f4b9e27d3a58",
  "status": "applied",
  "reason": null
}
```

`getStatus` 200 response, copied from `api/openapi.yaml`, example `optimized`:

```json
{
  "mode": "OPTIMIZED",
  "paused": false,
  "manual_pause": false,
  "reason": null,
  "actor": null,
  "changed_at": null,
  "resources": [
    {
      "name": "scheduler_invocations",
      "unit": "invocations",
      "period": "month",
      "class": "billing_quota",
      "limit": 14000000,
      "cutoff": 12600000,
      "emergency_cutoff": 13300000,
      "used": 7000000,
      "claimed": 7100000,
      "utilization": 50,
      "forecast": 13000000
    }
  ]
}
```

That mode passes `Check status`. All values are synthetic test data.

## Failure behaviour

| Condition | Behaviour in the file |
|---|---|
| Backend 429 on `listEvents` | `Classify pull` tests 429 and 503 first and returns `stop: true` with reason `backend 429`. `Stop run?` ends the run at `Stopped`. No retry, no cursor advance |
| Backend 503 on `listEvents` | Same branch, reason `backend 503` |
| Backend 429 or 503 on `submitEnrichment` | `Check enrichment` returns `stop: true` with reason `backend 429` or `backend 503`; `Stop enrichment?` ends the run. The key is not marked, so a later run selects the job again |
| Backend 401 | `Read status` stops with `status 401`; `Pull events` stops with `pull 401`; `Submit enrichment` stops with `enrichment 401`. No node refreshes a credential |
| Backend 403, 404 or 409 | The same non-2xx branches stop the run with the numeric status in the reason. 409 `already_enriched` therefore ends the run rather than skipping to the next job |
| Mode RESTRICTED, CRITICAL or PAUSED, or `paused: true` | `Check status` stops before any event is pulled |
| Inference 429, 503, any non-2xx, or a transport error | `Check inference` returns `stop: true` with reason `inference <status>`; the run ends. No enrichment is submitted |
| Inference returns no `fields` object | `Check inference` stops with reason `inference returned no fields` |
| Network error or timeout | `retryOnFail` is false and `maxTries` is 1, so the single attempt fails, `onError: continueRegularOutput` emits an error item, and the following Code node stops the run |
| n8n offline | Nothing runs. Deterministic matching, deduplication, quota enforcement and essential Telegram notifications are unaffected |

## Resource cost

Counted from the nodes: four `httpRequest` nodes, three of them against the backend. Let `S` be the jobs
selected in the page; the page holds at most 100 events, so `S ≤ 100`.

| Run shape | Backend HTTP requests | Inference requests |
|---|---|---|
| Opt-in or endpoint missing | 0 | 0 |
| Status read stops the run | 1 | 0 |
| Event pull stops the run | `1 + 1 = 2` | 0 |
| Page selects nothing | `1 + 1 = 2` | 0 |
| `S` jobs enriched | `1 + 1 + S = 2 + S` | `S` |
| One job enriched | `2 + 1 = 3` | 1 |
| Upper bound, 100 jobs | `2 + 100 = 102` | 100 |

There are no retries, so attempts equal requests. There is no schedule, so the monthly cost is a
function of how often an operator runs it.

| Quantity | Arithmetic | Result |
|---|---|---|
| Scheduled runs per month | no schedule node | 0 |
| Backend requests per month, never run | 0 × (2 + `S`) | 0 |
| Backend requests per month, one run per day for 31 days with one job | 31 × 3 | 93 |
| Inference requests per month, same cadence | 31 × 1 | 31 |
| Backend requests per month, same cadence at the upper bound | 31 × 102 | 3,162 |
| Inference requests per month, same cadence at the upper bound | 31 × 100 | 3,100 |

Governor units, from the operation descriptions in `api/openapi.yaml`: `getStatus` is read-only,
`listEvents` costs `ceil(batch_bytes / 4 KB)` read units per page, and `submitEnrichment` costs one write
per enriched job, reserved through the governor. A run with `S` enriched jobs reserves
`ceil(batch_bytes / 4 KB)` read units and `S` writes. The inference call is an external API call against
the approved endpoint's own limit; no price or quota is asserted here.

## Open assumptions

| Assumption | Status | Effect if wrong |
|---|---|---|
| `retryOnFail: false` with `maxTries: 1` is a single attempt | Unverified assumption; not verified against n8n documentation | The attempt arithmetic moves; the configured values do not |
| `neverError: true` passes a non-2xx response to the next Code node as data | Unverified assumption | A refusal would fail the node instead of producing the documented stop reason |
| The approved endpoint returns an object named `fields` whose members satisfy `EnrichmentFields` | Unverified assumption; no endpoint is specified in the repository | `Check inference` stops every run with `inference returned no fields` |
| `$getWorkflowStaticData('global')` survives between executions | Unverified assumption | The enrichment keys and the cursor would reset and jobs would be submitted again |
| One manual run per day is a plausible operator cadence | Unverified assumption; the file has no schedule | Only the worked monthly example moves; the per-run count does not |
