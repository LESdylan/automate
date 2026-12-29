# 01-job-digest

Source: [`automation/n8n/workflows/01-job-digest.json`](../../automation/n8n/workflows/01-job-digest.json).
Contract: [`api/openapi.yaml`](../../api/openapi.yaml). See the [folder README](README.md) for import,
activation, environment variables and the licence note.

## Purpose

Send one plain-text digest of the `job.matched` events collected since the stored cursor, then advance
the consumer cursor `digest`. The digest body is built from `payload.job_id`, `payload.score` and
`payload.explanation` of each selected event. When no event was selected, the body is `No new matches.`
and no mail is sent.

## Trigger

| Node | Type | Setting in the file |
|---|---|---|
| `Daily schedule` | `n8n-nodes-base.scheduleTrigger` 1.2 | `rule.interval[0]` = `field: days`, `triggerAtHour: 8`, `triggerAtMinute: 0` |

One run per day. There is no weekly variant in the file.

## API operations

| Node | Method and path | `operationId` | Notes |
|---|---|---|---|
| `Pull events` | `GET {{ $env.JOBRADAR_BASE_URL }}/v1/events` | `listEvents` | Query `after={{ $json.after }}`, `limit={{ $json.limit }}`; `Prepare pull` sets `limit: 100` |
| `Acknowledge` | `POST {{ $env.JOBRADAR_BASE_URL }}/v1/events/ack` | `acknowledgeEvents` | Body `{consumer, after}` with `consumer: 'digest'`; header `Idempotency-Key: ack:digest:<after>` |

`Pull events` repeats while `next_cursor` is not null: `More pages?` routes to `Next page`, which feeds
`Prepare pull` again. `Acknowledge` runs only when `Prepare ack` produced a non-empty `after`.

The workflow calls no other backend operation. It never requests a run and never changes a limit.

## Input and output schema

| Direction | Schema |
|---|---|
| `listEvents` query | `components.parameters.After` (string, max 128), `components.parameters.Limit` (integer 1..100, default 100) |
| `listEvents` response | `components.schemas.EventPage` — `events` (max 100) and `next_cursor` (string or null) |
| Selected event | [`api/schemas/job.matched.json`](../../api/schemas/job.matched.json), example [`api/examples/job.matched.json`](../../api/examples/job.matched.json) |
| `acknowledgeEvents` request | `components.schemas.AckRequest` — `consumer` matching `^[a-z0-9_-]{1,64}$`, `after` (1..128) |
| `acknowledgeEvents` response | `components.schemas.AckResult` — `consumer`, `after` |
| Errors | `components.schemas.Error` — `error.code`, `error.message`, optional `error.details` |

`Classify pull` keeps an event only when `type` is `job.matched` and `idempotency_key` is present and
unseen. It advances the local last-seen id over every event in the page, not only the selected ones.

## Credential setup

| Credential name | Type | Used by |
|---|---|---|
| `jobradar-bearer` | `httpHeaderAuth` | `Pull events`, `Acknowledge`. Header `Authorization`, value `Bearer <token>` |
| `jobradar-smtp` | `smtp` | `Send digest` |

| Variable | Used by |
|---|---|
| `JOBRADAR_BASE_URL` | both HTTP nodes |
| `JOBRADAR_DIGEST_FROM` | `Send digest` `fromEmail` |
| `JOBRADAR_DIGEST_TO` | `Send digest` `toEmail` |

## Retry limits

| Node | `retryOnFail` | `maxTries` | `waitBetweenTries` | `options.timeout` |
|---|---|---|---|---|
| `Pull events` | `true` | 3 | 2000 ms | 10000 ms |
| `Acknowledge` | `true` | 3 | 2000 ms | 10000 ms |
| `Send digest` | `true` | 3 | 2000 ms | not set |

Three attempts per node, that is one initial attempt and two retries, with a fixed 2000 ms pause. All
three nodes set `onError: continueRegularOutput` and `alwaysOutputData: true`, so an exhausted node
still emits an item and the following Code node classifies it. Both HTTP nodes set
`options.response.response.fullResponse: true` and `neverError: true`.

## Idempotency strategy

| Mechanism | Implementation in the file |
|---|---|
| Period guard | `Init digest` sets `period` to `new Date().toISOString().slice(0, 10)` and returns `skip: sd.digest_sent[period] === true`. `Already sent?` routes a skipped period to `Skip period`, which ends the run with no request |
| Event deduplication | `sd.digest_seen[idempotency_key]` persists across runs; `sd.digest_keys` deduplicates inside the run |
| Write key | `Idempotency-Key: ack:digest:<last event id>`. `api/openapi.yaml` states that acknowledging the same `after` again is a no-op |
| Cursor commit | `sd.digest_cursor` is written only in `Mark cursor`, which runs after `Ack ok?` is true |
| Period commit | `sd.digest_sent[period] = true` is set in the same `Mark cursor` node |

A failed send routes to `Stop no ack`: no acknowledgement, no cursor commit, no period commit. An
empty digest still reaches `Prepare ack`, so a page containing only other event types still advances
the cursor.

## Example request and response

`acknowledgeEvents` request body, copied from `api/openapi.yaml`, example `digest`:

```json
{
  "consumer": "digest",
  "after": "20260101000000.000000000#match/00000000000000000001"
}
```

`acknowledgeEvents` 200 response, copied from the same example:

```json
{
  "consumer": "digest",
  "after": "20260101000000.000000000#match/00000000000000000001"
}
```

`listEvents` 200 response, the `jobMatched` example of `api/openapi.yaml`, whose event is
[`api/examples/job.matched.json`](../../api/examples/job.matched.json):

```json
{
  "events": [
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
  ],
  "next_cursor": null
}
```

All values are synthetic test data.

## Failure behaviour

`Classify pull` maps a non-2xx status to `ok: false` and `error` = `body.error.code`, or
`transport_error` when the node reported an error, or `http_error` otherwise. `Pull ok?` then routes to
`Handle gap`, which resets only for `cursor_gap`; every other error ends at `Stop no ack`.

| Condition | Behaviour in the file |
|---|---|
| Backend 429 | `error` is `quota_exceeded` or `rate_limited`. `Handle gap` returns `reset: false`, the run ends at `Stop no ack`. No acknowledgement, cursor unchanged. The contract marks the refusal final for this run and returns `Retry-After`; no node reads that header |
| Backend 503 | `error` is `paused`. Same path as 429. No operation in this workflow resumes the system |
| Backend 401 | `error` is `unauthorized`. Same path as 429. No node refreshes the credential |
| Network error or 10 s timeout | The node fails, retries up to three attempts, then emits an item with `error`. `Classify pull` sees no `statusCode`, uses status 0 and `transport_error`, and the run ends at `Stop no ack` |
| Acknowledgement fails | `Classify ack` returns `ok: false`, `Ack ok?` routes to `Stop no ack`. The digest was already sent, so the next run repeats the batch; `sd.digest_seen` suppresses the repeats |
| Mail send fails | `Check send` returns `ok: false`, `Send ok?` routes to `Stop no ack`. Nothing is marked sent |
| Cursor gap, 409 `cursor_gap` | `Handle gap` sets `sd.digest_gap_reset`, clears the cursor to `''`, the batch and the keys, then `Reset cursor?` re-enters `Prepare pull` from the oldest retained event. A second gap in the same run ends at `Stop no ack`. The node does not read `details.oldest_cursor` |
| n8n offline | No run happens. The backend keeps appending to the bounded outbox, TTL 7 days and cap 10,000 items. On restart the workflow resumes from `sd.digest_cursor`; dropped history surfaces as `cursor_gap` |

## Resource cost

Counted from the nodes: two `httpRequest` nodes and one `emailSend` node. Let `P` be the pages pulled
and `A` the acknowledgements, `A` is 0 or 1.

`Init digest` seeds `sd.digest_last` from `sd.digest_cursor`, so `A` is 0 only when no event id has ever
been observed: an empty page on a fresh cursor. An empty page with a stored cursor still acknowledges
that cursor, which the contract treats as a no-op.

| Run shape | Backend HTTP requests | Mail messages |
|---|---|---|
| Period already sent | 0 | 0 |
| Empty page, no stored cursor | `1 + 0 = 1` | 0 |
| Empty page, cursor already stored | `1 + 1 = 2` | 0 |
| One page with events | `1 + 1 = 2` | 1 |
| `P` pages with events | `P + 1` | 1 |

The schedule is daily, so a 31-day month has 31 runs.

| Quantity | Arithmetic | Result |
|---|---|---|
| Runs per month | 1 per day × 31 days | 31 |
| Backend requests per month, one page and one acknowledgement | 31 × 2 | 62 |
| Backend requests per month, one page and no acknowledgement | 31 × 1 | 31 |
| Backend attempts per month, every node exhausting its retries | 31 × 2 × 3 | 186 |
| Mail messages per month, one non-empty digest per day | 31 × 1 | 31 |

Governor units, from the operation descriptions in `api/openapi.yaml`: `ceil(batch_bytes / 4 KB)` read
units per `listEvents` page, and one cursor write per `acknowledgeEvents`. A month with one page and one
acknowledgement per run therefore reserves `31 × ceil(batch_bytes / 4 KB)` read units and `31 × 1 = 31`
writes.

## Open assumptions

| Assumption | Status | Effect if wrong |
|---|---|---|
| `maxTries: 3` with `waitBetweenTries: 2000` is three attempts with a fixed pause | Unverified assumption; not verified against n8n documentation | The attempt arithmetic moves; the configured values do not |
| `neverError: true` passes a non-2xx response to `Classify pull` as data, so 429, 503 and 401 are classified rather than retried by the node | Unverified assumption | Those statuses would be retried three times before classification |
| `$getWorkflowStaticData('global')` survives between executions and is lost with the n8n volume | Unverified assumption | The period guard, the seen keys and the cursor would reset, repeating a digest |
| The trigger hour is interpreted in the instance's configured timezone | Unverified assumption | The digest arrives at a different local time |
