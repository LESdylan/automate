# 07-follow-up-reminders

Source: [`automation/n8n/workflows/07-follow-up-reminders.json`](../../automation/n8n/workflows/07-follow-up-reminders.json).
Contract: [`api/openapi.yaml`](../../api/openapi.yaml). See the [folder README](README.md) for import,
activation, environment variables and the licence note.

## Purpose

Remind the candidate about applications the backend has marked as due for attention. The backend
computes `needs_attention`; the workflow only reads it and sends one mail per application per day. It
never contacts a recruiter and never sends mail to an employer.

## Trigger

| Node | Type | Setting in the file |
|---|---|---|
| `Reminder schedule` | `n8n-nodes-base.scheduleTrigger` 1.2 | `rule.interval[0]` = `field: days`, `triggerAtHour: 9`, `triggerAtMinute: 0` |

One run per day.

## API operations

| Node | Method and path | `operationId` | Notes |
|---|---|---|---|
| `Read applications` | `GET {{ $env.JOBRADAR_BASE_URL }}/v1/applications` | `listApplications` | Query `needs_attention=true`, `after={{ $json.after }}`, `limit={{ $json.limit }}`; `Prepare list` sets `limit: 100` |

`Read applications` repeats while `next_cursor` is not null: `More pages?` routes to `Next page`, which
feeds `Prepare list` again. It is the only backend node in the file. The workflow performs no write and
calls no acknowledgement.

One non-backend operation sends the reminder: `Notify user`, an `emailSend` node with
`emailFormat: text`, `fromEmail` from `JOBRADAR_DIGEST_FROM` and `toEmail` from `JOBRADAR_DIGEST_TO`.
Its body states that the reminder is for the candidate only and that no employer is contacted.

## Input and output schema

| Direction | Schema |
|---|---|
| Query | `needs_attention` (boolean), `components.parameters.After`, `components.parameters.Limit` (1..100, default 100). `components.parameters.UserId` and `state` are also declared but are not sent by this node |
| Response | `components.schemas.ApplicationPage` — `applications` (max 100) and `next_cursor` |
| Record | `components.schemas.Application` — `user_id`, `job_id`, `state`, `changed_at`, `needs_attention`, `history[]` of `RecordedTransition` |
| State values | `components.schemas.ApplicationState`: `discovered`, `saved`, `ignored`, `applied`, `interview`, `offer`, `rejected`, `withdrawn` |
| Related events | [`api/schemas/application.created.json`](../../api/schemas/application.created.json), [`api/schemas/application.status_changed.json`](../../api/schemas/application.status_changed.json) |
| Errors | `components.schemas.Error` |

`Classify list` keeps a record only when `needs_attention === true`. `api/openapi.yaml` states that the
flag is computed by the backend and that the consumer never recomputes it.

## Credential setup

| Credential name | Type | Used by |
|---|---|---|
| `jobradar-bearer` | `httpHeaderAuth` | `Read applications`. Header `Authorization`, value `Bearer <token>` |
| `jobradar-smtp` | `smtp` | `Notify user` |

| Variable | Used by |
|---|---|
| `JOBRADAR_BASE_URL` | `Read applications` |
| `JOBRADAR_DIGEST_FROM` | `Notify user` `fromEmail` |
| `JOBRADAR_DIGEST_TO` | `Notify user` `toEmail` |

## Retry limits

| Node | `retryOnFail` | `maxTries` | `waitBetweenTries` | `options.timeout` |
|---|---|---|---|---|
| `Read applications` | `true` | 3 | 2000 ms | 10000 ms |
| `Notify user` | `true` | 3 | 2000 ms | not set |

Three attempts per node, one initial attempt and two retries, with a fixed 2000 ms pause. Both set
`onError: continueRegularOutput` and `alwaysOutputData: true`. `Read applications` sets
`fullResponse: true` and `neverError: true`.

## Idempotency strategy

| Mechanism | Implementation in the file |
|---|---|
| Reminder key | `user_id + ':' + job_id + ':' + state + ':' + sd.reminder_day`, where `reminder_day` is `new Date().toISOString().slice(0, 10)` |
| Deduplication | `sd.reminded[key]` persists across runs; `Classify list` skips a record whose key is already present |
| Key commit | `Record reminder` sets `sd.reminded[key]` only when the send produced no `error` |
| Batch isolation | `sd.reminder_current` holds the key of the reminder being sent; `Split reminders` uses `batchSize: 1` |
| Backend writes | none, so no `Idempotency-Key` header is sent |

At most one reminder per application per state per UTC day. No node prunes `sd.reminded`, so the map
grows by one entry per reminded application per day.

## Example request and response

`listApplications` request, query parameters with the example values from `api/openapi.yaml`
(`components.parameters.After`, `components.parameters.Limit`) and the node's literal filter:

| Query parameter | Example value | Source |
|---|---|---|
| `needs_attention` | `true` | `Read applications` node parameter |
| `after` | `20260101000000.000000000#job/00000000000000000001` | `components.parameters.After` example |
| `limit` | `100` | `components.parameters.Limit` example |

`listApplications` 200 response, copied from `api/openapi.yaml`, example `oneApplication`:

```json
{
  "applications": [
    {
      "user_id": "u_0001",
      "job_id": "3f9a1c04b7e25d8a6c10f4b9e27d3a58",
      "state": "applied",
      "changed_at": "2026-01-02T00:00:00Z",
      "needs_attention": true,
      "history": [
        {
          "from": null,
          "to": "discovered",
          "at": "2026-01-01T00:00:00Z",
          "actor": "u_0001",
          "action_id": "initial-0001"
        },
        {
          "from": "discovered",
          "to": "applied",
          "at": "2026-01-02T00:00:00Z",
          "actor": "u_0001",
          "action_id": "action-0002"
        }
      ]
    }
  ],
  "next_cursor": null
}
```

The reminder key for that record on 2026-01-02 is
`u_0001:3f9a1c04b7e25d8a6c10f4b9e27d3a58:applied:2026-01-02`. All values are synthetic test data.

## Failure behaviour

| Condition | Behaviour in the file |
|---|---|
| Backend 429 | `Classify list` returns `ok: false` with `error` `quota_exceeded` or `rate_limited`. `List ok?` routes to `Stop day`. No reminder is sent and `sd.reminded` is unchanged. The contract marks the refusal final for this run; no node reads `Retry-After` |
| Backend 503 | Same path, `error` `paused`. No operation here resumes the system |
| Backend 401 | Same path, `error` `unauthorized`. No node refreshes the credential |
| Network error or 10 s timeout | `Read applications` retries up to three attempts, then emits an error item; `Classify list` sees no `statusCode`, uses status 0 and `transport_error`, and the run ends at `Stop day` |
| Mail send fails | `Notify user` exhausts its retries and emits an error item; `Record reminder` does not mark the key, so the next run reminds again. Within the same UTC day the key is unchanged |
| A later page fails | The pages already read stay in `sd.reminder_batch`, but `List ok?` routes to `Stop day` before `Collect reminders`, so nothing from that run is sent |
| n8n offline | No reminder is sent. The backend still computes `needs_attention` and still serves the list on the next run. The day is skipped and picked up by the next schedule |

## Resource cost

Counted from the nodes: one `httpRequest` node and one `emailSend` node. Let `P` be the pages read and
`R` the reminders sent.

| Run shape | Backend HTTP requests | Backend writes | Mail messages |
|---|---|---|---|
| One page, nothing due | 1 | 0 | 0 |
| One page, `R` due applications | 1 | 0 | `R` |
| `P` pages | `P` | 0 | `R` |

The schedule is daily, so a 31-day month has 31 runs.

| Quantity | Arithmetic | Result |
|---|---|---|
| Runs per month | 1 per day × 31 days | 31 |
| Backend requests per month, one page per run | 31 × 1 | 31 |
| Backend attempts per month, every read exhausting its retries | 31 × 1 × 3 | 93 |
| Backend writes per month | 31 × 0 | 0 |
| Mail messages per month | 31 × `R` | 31 at `R = 1` |

Governor units, from the operation description in `api/openapi.yaml`: `listApplications` reserves read
cost through the governor and the workflow reserves no write. A month with one page per run reserves
31 read reservations and zero writes.

## Open assumptions

| Assumption | Status | Effect if wrong |
|---|---|---|
| `maxTries: 3` with `waitBetweenTries: 2000` is three attempts with a fixed pause | Unverified assumption; not verified against n8n documentation | The attempt arithmetic moves; the configured values do not |
| `neverError: true` passes a non-2xx response to `Classify list` as data | Unverified assumption | 429, 503 and 401 would be retried three times before classification |
| `$getWorkflowStaticData('global')` survives between executions and is lost with the n8n volume | Unverified assumption | The day keys would reset and an application could be reminded twice in one day |
| The trigger hour is interpreted in the instance's configured timezone, while the reminder key uses UTC | Unverified assumption | A run near midnight could use a different day key than the operator expects |
