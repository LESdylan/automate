# 05-budget-alert

Source: [`automation/n8n/workflows/05-budget-alert.json`](../../automation/n8n/workflows/05-budget-alert.json).
Contract: [`api/openapi.yaml`](../../api/openapi.yaml). See the [folder README](README.md) for import,
activation, environment variables and the licence note.

## Purpose

Forward `quota.warning`, `quota.critical`, `system.paused` and `system.resumed` events to an operator
mailbox, then advance the consumer cursor `budget`. The workflow reads and notifies. It never changes a
limit, never resumes the system and never requests a run.

## Trigger

| Node | Type | Setting in the file |
|---|---|---|
| `Budget schedule` | `n8n-nodes-base.scheduleTrigger` 1.2 | `rule.interval[0]` = `field: minutes`, `minutesInterval: 5` |

## API operations

| Node | Method and path | `operationId` | Notes |
|---|---|---|---|
| `Pull events` | `GET {{ $env.JOBRADAR_BASE_URL }}/v1/events` | `listEvents` | Query `after={{ $json.after }}`, `limit={{ $json.limit }}`; `Prepare pull` sets `limit: 100` |
| `Acknowledge` | `POST {{ $env.JOBRADAR_BASE_URL }}/v1/events/ack` | `acknowledgeEvents` | Body `{consumer, after}` with `consumer: 'budget'`; header `Idempotency-Key: ack:budget:<after>` |

`Pull events` repeats while `next_cursor` is not null. `Acknowledge` runs only when `Prepare ack`
produced a non-empty `after`. These are the only two backend operations in the file.

One non-backend operation sends the alert: `Send alert`, an `emailSend` node with `emailFormat: text`,
`fromEmail` from `JOBRADAR_DIGEST_FROM` and `toEmail` from `JOBRADAR_ALERT_TO`.

`Format alert` builds the body from the payload fields declared in `api/schemas/`:

| Event type | Fields read |
|---|---|
| `quota.warning`, `quota.critical` | `name`, `period`, `mode`, `used`, `limit`, `utilization`, `forecast` |
| `system.paused`, `system.resumed` | `reason`, `actor`, `mode` |

## Input and output schema

| Direction | Schema |
|---|---|
| `listEvents` query | `components.parameters.After`, `components.parameters.Limit` (1..100, default 100) |
| `listEvents` response | `components.schemas.EventPage` |
| Selected events | [`quota.warning`](../../api/schemas/quota.warning.json), [`quota.critical`](../../api/schemas/quota.critical.json), [`system.paused`](../../api/schemas/system.paused.json), [`system.resumed`](../../api/schemas/system.resumed.json) |
| Examples | [`quota.warning`](../../api/examples/quota.warning.json), [`quota.critical`](../../api/examples/quota.critical.json), [`system.paused`](../../api/examples/system.paused.json), [`system.resumed`](../../api/examples/system.resumed.json) |
| `acknowledgeEvents` request | `components.schemas.AckRequest` |
| `acknowledgeEvents` response | `components.schemas.AckResult` |
| Errors | `components.schemas.Error` |

## Credential setup

| Credential name | Type | Used by |
|---|---|---|
| `jobradar-bearer` | `httpHeaderAuth` | `Pull events`, `Acknowledge`. Header `Authorization`, value `Bearer <token>` |
| `jobradar-smtp` | `smtp` | `Send alert` |

| Variable | Used by |
|---|---|
| `JOBRADAR_BASE_URL` | both HTTP nodes |
| `JOBRADAR_DIGEST_FROM` | `Send alert` `fromEmail` |
| `JOBRADAR_ALERT_TO` | `Send alert` `toEmail` |

## Retry limits

| Node | `retryOnFail` | `maxTries` | `waitBetweenTries` | `options.timeout` |
|---|---|---|---|---|
| `Pull events` | `true` | 3 | 2000 ms | 10000 ms |
| `Send alert` | `true` | 3 | 2000 ms | not set |
| `Acknowledge` | `true` | 3 | 2000 ms | 10000 ms |

Three attempts per node, one initial attempt and two retries, with a fixed 2000 ms pause. All three set
`onError: continueRegularOutput` and `alwaysOutputData: true`. Both HTTP nodes set `fullResponse: true`
and `neverError: true`.

## Idempotency strategy

| Mechanism | Implementation in the file |
|---|---|
| Quota alert key | `payload.name + '\|' + payload.period + '\|' + payload.mode`. One alert per resource, period and mode |
| System alert key | The event `idempotency_key`. One alert per state change |
| Alert deduplication | `sd.budget_alerted` persists across runs; `Init budget` aliases it as `sd.budget_seen`, and `sd.budget_keys` deduplicates inside the run |
| Write key | `Idempotency-Key: ack:budget:<last event id>`; acknowledging the same `after` again is a no-op |
| Cursor commit | `sd.budget_cursor` is written only in `Mark cursor`, after `Ack ok?` is true |

`Record alert` runs after `Send alert` on the regular output branch and marks the key without testing
the send result. An alert that exhausted its retries is therefore dropped, and the cursor still
advances. This is the one workflow that acknowledges past a failed external effect.

## Example request and response

`acknowledgeEvents` request body, copied from `api/openapi.yaml`, example `digest`. The node sends
`consumer: 'budget'`; the example below is the contract example, unchanged:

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

`listEvents` 200 response, the `quotaWarning` example of `api/openapi.yaml`, whose event is
[`api/examples/quota.warning.json`](../../api/examples/quota.warning.json):

```json
{
  "events": [
    {
      "id": "20260101000000.000000000#quota/00000000000000000001",
      "type": "quota.warning",
      "schema_version": 1,
      "occurred_at": "2026-01-01T00:00:00Z",
      "correlation_id": "tick-20260101000000",
      "idempotency_key": "quota.warning:scheduler_invocations:month:OPTIMIZED",
      "payload": {
        "name": "scheduler_invocations",
        "unit": "invocations",
        "period": "month",
        "used": 7000000,
        "claimed": 7100000,
        "limit": 14000000,
        "cutoff": 12600000,
        "utilization": 50,
        "forecast": 13000000,
        "mode": "OPTIMIZED"
      }
    }
  ],
  "next_cursor": null
}
```

The alert key for that event is `scheduler_invocations|month|OPTIMIZED`. All values are synthetic test
data.

## Failure behaviour

`Classify pull` maps a non-2xx status to `ok: false` with `error` = `body.error.code`, `transport_error`
or `http_error`. `Pull ok?` routes to `Handle gap`, which resets only for `cursor_gap`; every other
error ends at `Stop no ack`.

| Condition | Behaviour in the file |
|---|---|
| Backend 429 | `error` is `quota_exceeded` or `rate_limited`. The run ends at `Stop no ack`, no acknowledgement, cursor unchanged. The contract marks the refusal final for this run; no node reads `Retry-After` |
| Backend 503 | `error` is `paused`. Same path. The workflow reports the pause and never clears it |
| Backend 401 | `error` is `unauthorized`. Same path. No node refreshes the credential |
| Network error or 10 s timeout | The node retries up to three attempts, then emits an error item; the classifier uses status 0 and `transport_error` and the run ends at `Stop no ack` |
| Mail send fails | `Send alert` exhausts its retries and emits an error item; `Record alert` still marks the key, the loop continues and the cursor advances. The alert is lost |
| Acknowledgement fails | `Ack ok?` routes to `Stop no ack`. The alerts were already sent and their keys marked, so the next run replays the batch and suppresses the repeats |
| Cursor gap, 409 `cursor_gap` | `Handle gap` sets `sd.budget_gap_reset`, clears the cursor to `''`, the batch and the keys, and re-enters `Prepare pull` from the oldest retained event. A second gap in the same run ends at `Stop no ack`. The node does not read `details.oldest_cursor` |
| n8n offline | No alert is sent. The backend keeps appending to the bounded outbox, TTL 7 days and cap 10,000 items, and enforces the governor without n8n. On restart the workflow resumes from `sd.budget_cursor`. A gap resets to the oldest retained event, and the retained events whose keys are already in `sd.budget_alerted` are not sent again |

## Resource cost

Counted from the nodes: two `httpRequest` nodes and one `emailSend` node. Let `P` be the pages pulled,
`A` the acknowledgements (0 or 1) and `N` the alerts selected in the run.

`Init budget` seeds `sd.budget_last` from `sd.budget_cursor`, so `A` is 0 only when no event id has ever
been observed: an empty page on a fresh cursor. An empty page with a stored cursor still acknowledges
that cursor, which the contract treats as a no-op.

| Run shape | Backend HTTP requests | Mail messages |
|---|---|---|
| Empty page, no stored cursor | `1 + 0 = 1` | 0 |
| Empty page, cursor already stored | `1 + 1 = 2` | 0 |
| One page with alerts | `1 + 1 = 2` | `N` |
| `P` pages with alerts | `P + 1` | `N` |

The schedule is every 5 minutes.

| Quantity | Arithmetic | Result |
|---|---|---|
| Runs per hour | 60 / 5 | 12 |
| Runs per day | 12 × 24 | 288 |
| Runs per month | 288 × 31 | 8,928 |
| Backend requests per month, one page and one acknowledgement | 8,928 × 2 | 17,856 |
| Backend requests per month, one page and no acknowledgement | 8,928 × 1 | 8,928 |
| Backend attempts per month, every node exhausting its retries | 8,928 × 2 × 3 | 53,568 |
| Mail messages per month | 8,928 × `N` | 8,928 at `N = 1` |

`N` is bounded by the deduplication keys, not by the run count: one alert per
`(name, period, mode)` and one per system state change. A steady state therefore sends far fewer than
8,928 messages.

Governor units, from the operation descriptions in `api/openapi.yaml`: `ceil(batch_bytes / 4 KB)` read
units per `listEvents` page and one cursor write per `acknowledgeEvents`. A month with one page and one
acknowledgement per run reserves `8,928 × ceil(batch_bytes / 4 KB)` read units and `8,928 × 1 = 8,928`
writes.

## Open assumptions

| Assumption | Status | Effect if wrong |
|---|---|---|
| `maxTries: 3` with `waitBetweenTries: 2000` is three attempts with a fixed pause | Unverified assumption; not verified against n8n documentation | The attempt arithmetic moves; the configured values do not |
| `neverError: true` passes a non-2xx response to `Classify pull` as data | Unverified assumption | 429, 503 and 401 would be retried three times before classification |
| `onError: continueRegularOutput` routes an exhausted `Send alert` into `Record alert` | Unverified assumption | A failed send would end the run instead of dropping the alert, and the cursor would not advance |
| `$getWorkflowStaticData('global')` survives between executions and is lost with the n8n volume | Unverified assumption | Alert keys would reset and the same state change would be reported again |
