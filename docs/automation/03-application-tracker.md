# 03-application-tracker

Source: [`automation/n8n/workflows/03-application-tracker.json`](../../automation/n8n/workflows/03-application-tracker.json).
Contract: [`api/openapi.yaml`](../../api/openapi.yaml). See the [folder README](README.md) for import,
activation, environment variables and the licence note.

## Purpose

Mirror `application.created` and `application.status_changed` events into one authorized spreadsheet,
then advance the consumer cursor `tracker`. The backend stays the only authority on application state;
the spreadsheet is a copy.

## Trigger

| Node | Type | Setting in the file |
|---|---|---|
| `Tracker schedule` | `n8n-nodes-base.scheduleTrigger` 1.2 | `rule.interval[0]` = `field: minutes`, `minutesInterval: 15` |

## API operations

| Node | Method and path | `operationId` | Notes |
|---|---|---|---|
| `Pull events` | `GET {{ $env.JOBRADAR_BASE_URL }}/v1/events` | `listEvents` | Query `after={{ $json.after }}`, `limit={{ $json.limit }}`; `Prepare pull` sets `limit: 100` |
| `Acknowledge` | `POST {{ $env.JOBRADAR_BASE_URL }}/v1/events/ack` | `acknowledgeEvents` | Body `{consumer, after}` with `consumer: 'tracker'`; header `Idempotency-Key: ack:tracker:<after>` |

`Pull events` repeats while `next_cursor` is not null. `Acknowledge` runs only when `Prepare ack`
produced a non-empty `after`.

The file contains no `recordApplicationStatus` node. The tracker never writes application state back to
the backend.

One non-backend operation writes the copy: `Upsert row`, a `googleSheets` node with `resource: sheet`,
`operation: appendOrUpdate`, `documentId` from `JOBRADAR_SHEET_ID` in mode `id`, `sheetName` from
`JOBRADAR_SHEET_TAB` in mode `name`, and `matchingColumns: ["row_key"]`.

| Sheet column | Expression in the file |
|---|---|
| `row_key` | `={{ $json.user_id + ':' + $json.payload.job_id }}` |
| `user_id` | `={{ $json.user_id }}` |
| `job_id` | `={{ $json.payload.job_id }}` |
| `state` | `={{ $json.payload.state \|\| $json.payload.to }}` |
| `changed_at` | `={{ $json.payload.changed_at }}` |
| `event_type` | `={{ $json.type }}` |
| `event_id` | `={{ $json.id }}` |

`payload.state` is the `application.created` field and `payload.to` is the
`application.status_changed` field, both as declared in `api/schemas/`.

## Input and output schema

| Direction | Schema |
|---|---|
| `listEvents` query | `components.parameters.After`, `components.parameters.Limit` (1..100, default 100) |
| `listEvents` response | `components.schemas.EventPage` |
| Selected events | [`api/schemas/application.created.json`](../../api/schemas/application.created.json) and [`api/schemas/application.status_changed.json`](../../api/schemas/application.status_changed.json) |
| Examples | [`api/examples/application.created.json`](../../api/examples/application.created.json), [`api/examples/application.status_changed.json`](../../api/examples/application.status_changed.json) |
| `acknowledgeEvents` request | `components.schemas.AckRequest` |
| `acknowledgeEvents` response | `components.schemas.AckResult` |
| Errors | `components.schemas.Error` |

The selection expression in `Classify pull` is
`e.type === 'application.created' || e.type === 'application.status_changed' && e.idempotency_key`.
`&&` binds tighter than `||`, so the `idempotency_key` test applies only to the second operand. Both
schemas require `idempotency_key`, so a conforming event always carries one.

## Credential setup

| Credential name | Type | Used by |
|---|---|---|
| `jobradar-bearer` | `httpHeaderAuth` | `Pull events`, `Acknowledge`. Header `Authorization`, value `Bearer <token>` |
| `jobradar-sheets` | `googleSheetsOAuth2Api` | `Upsert row` |

| Variable | Used by | Fallback in the file |
|---|---|---|
| `JOBRADAR_BASE_URL` | both HTTP nodes | none |
| `JOBRADAR_SHEET_ID` | `Upsert row` `documentId` | none |
| `JOBRADAR_SHEET_TAB` | `Upsert row` `sheetName` | `'Applications'` |

The spreadsheet must already contain the seven columns listed above, with `row_key` as the matching
column. Authorize only the spreadsheet the operator owns.

## Retry limits

| Node | `retryOnFail` | `maxTries` | `waitBetweenTries` | `options.timeout` |
|---|---|---|---|---|
| `Pull events` | `true` | 3 | 2000 ms | 10000 ms |
| `Upsert row` | `true` | 3 | 2000 ms | not set |
| `Acknowledge` | `true` | 3 | 2000 ms | 10000 ms |

Three attempts per node, one initial attempt and two retries, with a fixed 2000 ms pause. All three set
`onError: continueRegularOutput` and `alwaysOutputData: true`. Both HTTP nodes set `fullResponse: true`
and `neverError: true`.

## Idempotency strategy

| Mechanism | Implementation in the file |
|---|---|
| Event deduplication | `sd.tracker_seen[idempotency_key]` persists across runs; `sd.tracker_keys` deduplicates inside the run |
| Row identity | `row_key` is `user_id + ':' + job_id` and is the only matching column, so `appendOrUpdate` updates the existing row instead of appending a second one |
| Write key | `Idempotency-Key: ack:tracker:<last event id>`; acknowledging the same `after` again is a no-op |
| Cursor commit | `sd.tracker_cursor` and `sd.tracker_seen` are written only in `Mark cursor`, after `Ack ok?` is true |
| Repeated batch | A crash between an upsert and the acknowledgement repeats the batch; the upsert on `row_key` makes the repeat harmless |

## Example request and response

`acknowledgeEvents` request body, copied from `api/openapi.yaml`, example `digest`. The node sends
`consumer: 'tracker'`; the example below is the contract example, unchanged:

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

`listEvents` 200 response, the `applicationStatusChanged` example of `api/openapi.yaml`, whose event is
[`api/examples/application.status_changed.json`](../../api/examples/application.status_changed.json):

```json
{
  "events": [
    {
      "id": "20260102000000.000000000#app/00000000000000000002",
      "type": "application.status_changed",
      "schema_version": 1,
      "occurred_at": "2026-01-02T00:00:00Z",
      "correlation_id": "tick-20260102000000",
      "user_id": "u_0001",
      "idempotency_key": "application.status_changed:u_0001:3f9a1c04b7e25d8a6c10f4b9e27d3a58:2",
      "payload": {
        "job_id": "3f9a1c04b7e25d8a6c10f4b9e27d3a58",
        "from": "discovered",
        "to": "applied",
        "actor": "u_0001",
        "changed_at": "2026-01-02T00:00:00Z",
        "note": "Applied through the company site."
      }
    }
  ],
  "next_cursor": null
}
```

All values are synthetic test data.

## Failure behaviour

`Classify pull` maps a non-2xx status to `ok: false` with `error` = `body.error.code`, `transport_error`
or `http_error`. `Pull ok?` routes to `Handle gap`, which resets only for `cursor_gap`; every other
error ends at `Stop no ack`.

| Condition | Behaviour in the file |
|---|---|
| Backend 429 | `error` is `quota_exceeded` or `rate_limited`. The run ends at `Stop no ack`, no acknowledgement, cursor unchanged. The contract marks the refusal final for this run; no node reads `Retry-After` |
| Backend 503 | `error` is `paused`. Same path. No operation here resumes the system |
| Backend 401 | `error` is `unauthorized`. Same path. No node refreshes the credential |
| Network error or 10 s timeout | The node retries up to three attempts, then emits an error item; the classifier uses status 0 and `transport_error` and the run ends at `Stop no ack` |
| Spreadsheet upsert fails | `Check upsert` returns `ok: false` and `Upsert ok?` routes to `Stop no ack`. The remaining events of the batch are not written and the cursor does not advance |
| Acknowledgement fails | `Ack ok?` routes to `Stop no ack`. The rows are already written; the next run repeats the batch and the upsert absorbs it |
| Cursor gap, 409 `cursor_gap` | `Handle gap` sets `sd.tracker_gap_reset`, clears the cursor to `''`, the batch and the keys, and re-enters `Prepare pull` from the oldest retained event. A second gap in the same run ends at `Stop no ack`. The node does not read `details.oldest_cursor` |
| n8n offline | No run happens. The backend keeps appending to the bounded outbox, TTL 7 days and cap 10,000 items, and remains the only authority on state. On restart the workflow resumes from `sd.tracker_cursor` |

## Resource cost

Counted from the nodes: two `httpRequest` nodes and one `googleSheets` node. Let `P` be the pages pulled,
`A` the acknowledgements (0 or 1) and `E` the events collected in the run.

`Init tracker` seeds `sd.tracker_last` from `sd.tracker_cursor`, so `A` is 0 only when no event id has
ever been observed: an empty page on a fresh cursor. An empty page with a stored cursor still
acknowledges that cursor, which the contract treats as a no-op.

| Run shape | Backend HTTP requests | Spreadsheet upserts |
|---|---|---|
| Empty page, no stored cursor | `1 + 0 = 1` | 0 |
| Empty page, cursor already stored | `1 + 1 = 2` | 0 |
| One page with events | `1 + 1 = 2` | `E` |
| `P` pages with events | `P + 1` | `E` |

The schedule is every 15 minutes.

| Quantity | Arithmetic | Result |
|---|---|---|
| Runs per day | (60 / 15) × 24 = 4 × 24 | 96 |
| Runs per month | 96 × 31 | 2,976 |
| Backend requests per month, one page and one acknowledgement | 2,976 × 2 | 5,952 |
| Backend requests per month, one page and no acknowledgement | 2,976 × 1 | 2,976 |
| Backend attempts per month, every node exhausting its retries | 2,976 × 2 × 3 | 17,856 |
| Spreadsheet upserts per month | 2,976 × `E` | 2,976 at `E = 1` |

Governor units, from the operation descriptions in `api/openapi.yaml`: `ceil(batch_bytes / 4 KB)` read
units per `listEvents` page and one cursor write per `acknowledgeEvents`. A month with one page and one
acknowledgement per run reserves `2,976 × ceil(batch_bytes / 4 KB)` read units and `2,976 × 1 = 2,976`
writes. The spreadsheet upsert is an external API call and reserves no backend unit.

## Open assumptions

| Assumption | Status | Effect if wrong |
|---|---|---|
| `maxTries: 3` with `waitBetweenTries: 2000` is three attempts with a fixed pause | Unverified assumption; not verified against n8n documentation | The attempt arithmetic moves; the configured values do not |
| `neverError: true` passes a non-2xx response to `Classify pull` as data | Unverified assumption | 429, 503 and 401 would be retried three times before classification |
| `appendOrUpdate` with `matchingColumns: ["row_key"]` updates an existing row rather than appending | Unverified assumption | A repeated batch would create duplicate rows instead of being harmless |
| `$getWorkflowStaticData('global')` survives between executions and is lost with the n8n volume | Unverified assumption | The seen keys and the cursor would reset, repeating a batch |
