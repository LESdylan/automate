# 04-source-discovery

Source: [`automation/n8n/workflows/04-source-discovery.json`](../../automation/n8n/workflows/04-source-discovery.json).
Contract: [`api/openapi.yaml`](../../api/openapi.yaml). See the [folder README](README.md) for import,
activation, environment variables and the licence note.

## Purpose

Import an explicitly permitted list of `(provider, token)` pairs and propose each valid pair for
quota-approved validation. The workflow reports accepted and rejected rows. It does not register a
source and it does not crawl anything.

## Trigger

| Node | Type | Setting in the file |
|---|---|---|
| `Manual trigger` | `n8n-nodes-base.manualTrigger` 1 | no parameters |

There is no schedule node in the file. The workflow runs only when an operator starts it.

## API operations

| Node | Method and path | `operationId` | Notes |
|---|---|---|---|
| `Propose candidate` | `POST {{ $env.JOBRADAR_BASE_URL }}/v1/sources/candidates` | `proposeSourceCandidates` | Body `{candidates: [candidate]}`, one candidate per call; header `Idempotency-Key: candidate:<source_id>` |

`Split candidates` uses `batchSize: 1`. `Skip row?` routes an invalid row straight to `Record result`,
so an invalid row produces no request.

`Read company list` parses `JOBRADAR_COMPANY_LIST` as JSON and stops the run when the value is not valid
JSON, is not a non-empty array, or holds more than 25 entries. For each row it lowercases `provider`,
requires it to be `greenhouse`, `lever` or `ashby`, and requires `token` to match `^[A-Za-z0-9_-]{1,64}$`.
`source_id` is `provider + ':' + token.toLowerCase()`. An optional `company_name` is truncated to 256
characters.

Registration is a separate human-approved step. `api/openapi.yaml` states that registration is not
exposed by this API and that accepted candidates stay disabled until approved.

## Input and output schema

| Direction | Schema |
|---|---|
| Request | `components.schemas.SourceCandidatesRequest` — `candidates` 1..25 of `SourceCandidate` |
| `SourceCandidate` | `provider` (`components.schemas.Provider`: `greenhouse`, `lever`, `ashby`), `token` matching `^[A-Za-z0-9_-]{1,64}$`, optional `company_name` (1..256) |
| Response | 202, `components.schemas.SourceCandidatesResult` — `candidates[]` of `SourceCandidateResult` |
| `SourceCandidateResult` | `source_id`, `provider`, `token`, `validation_result` in `pending, valid, invalid`, `state` (`components.schemas.SourceState`), `reason` |
| Resulting event | [`api/schemas/source.discovered.json`](../../api/schemas/source.discovered.json), example [`api/examples/source.discovered.json`](../../api/examples/source.discovered.json) |
| Errors | `components.schemas.Error` |

`Classify candidate` reads `body.candidates[0].validation_result`, defaulting to `pending`, and
`body.candidates[0].reason`. `Report` counts `pending` and `valid` as accepted and everything else as
rejected.

## Credential setup

| Credential name | Type | Used by |
|---|---|---|
| `jobradar-bearer` | `httpHeaderAuth` | `Propose candidate`. Header `Authorization`, value `Bearer <token>` |

| Variable | Used by | Fallback in the file |
|---|---|---|
| `JOBRADAR_BASE_URL` | `Propose candidate` | none |
| `JOBRADAR_COMPANY_LIST` | `Read company list` | `'[]'`, which the node reports as empty and stops |

Shape of `JOBRADAR_COMPANY_LIST`, with synthetic values:

```json
[
  { "provider": "lever", "token": "acme", "company_name": "Acme" }
]
```

The list carries provider and board token pairs only. It is not a company database and must contain no
personal data.

## Retry limits

| Node | `retryOnFail` | `maxTries` | `waitBetweenTries` | `options.timeout` |
|---|---|---|---|---|
| `Propose candidate` | `true` | 3 | 2000 ms | 10000 ms |

Three attempts, one initial attempt and two retries, with a fixed 2000 ms pause. The node sets
`onError: continueRegularOutput`, `alwaysOutputData: true`, `fullResponse: true` and `neverError: true`.
It is the only node in the file with retry settings.

## Idempotency strategy

| Mechanism | Implementation in the file |
|---|---|
| Deterministic identity | `source_id` is `provider + ':' + token.toLowerCase()`. `api/openapi.yaml` states that re-importing the same pair is a no-op because `source_id` is deterministic |
| Write key | `Idempotency-Key: candidate:<source_id>`, independent of the run, so re-running the same list replays the same keys |
| Row isolation | `sd.candidate_current` holds the row being processed; `Record result` appends one result per row to `sd.discovery_results` |
| Report reset | `Report` clears `sd.discovery_results` after reading it, so a second run starts from an empty report |

## Example request and response

`proposeSourceCandidates` request body, copied from `api/openapi.yaml`, example `oneCandidate`:

```json
{
  "candidates": [
    { "provider": "lever", "token": "acme", "company_name": "Acme" }
  ]
}
```

`proposeSourceCandidates` 202 response, copied from the same example:

```json
{
  "candidates": [
    {
      "source_id": "lever:acme",
      "provider": "lever",
      "token": "acme",
      "validation_result": "pending",
      "state": "disabled",
      "reason": null
    }
  ]
}
```

All values are synthetic test data.

## Failure behaviour

| Condition | Behaviour in the file |
|---|---|
| Backend 429 | `Classify candidate` returns `status: 'rejected'` with `reason` `quota_exceeded` or `rate_limited`. `Record result` stores the row and the loop continues with the next candidate. The contract marks the refusal final for this run; no node reads `Retry-After` |
| Backend 503 | Same path, `reason` `paused`. No operation here resumes the system |
| Backend 401 | Same path, `reason` `unauthorized`. No node refreshes the credential |
| Backend 400 or 403 | Same path, `reason` is the returned code, for example `invalid_request` or `forbidden` |
| Network error or 10 s timeout | The node retries up to three attempts, then emits an error item; `Classify candidate` uses status 0 and `transport_error` and records the row as rejected |
| Invalid list value | `Read company list` returns a non-empty `error`; `List ok?` routes to `Stop invalid list` and no request is made |
| Invalid row | `Prepare candidate` returns `skip: true` with `reason: 'invalid provider or token'`; `Skip row?` bypasses the HTTP node and `Record result` stores the row, which `Report` lists as rejected |
| n8n offline | Nothing runs. The workflow is manual, so no candidate is proposed and no probe cost is reserved |

`Report` always emits the note `Accepted candidates stay disabled until a human approves registration.`

## Resource cost

Counted from the nodes: one `httpRequest` node and no other external node. Let `V` be the valid rows in
the list; the node caps the list at 25, so `V ≤ 25`.

| Run shape | Backend HTTP requests |
|---|---|
| Invalid or empty list | 0 |
| `V` valid rows | `V` |
| Full list of 25 valid rows | 25 |
| Full list, every node exhausting its retries | 25 × 3 = 75 |

There is no schedule, so the monthly cost is a function of how often an operator runs it.

| Quantity | Arithmetic | Result |
|---|---|---|
| Scheduled runs per month | no schedule node | 0 |
| Backend requests per month, never run | 0 × `V` | 0 |
| Backend requests per month, one full run per day for 31 days | 31 × 25 | 775 |
| Backend attempts per month, same cadence with every node exhausting its retries | 31 × 25 × 3 | 2,325 |

Governor units, from the operation description in `api/openapi.yaml`: the backend reserves probe cost
before any fetch and never fetches synchronously, so each accepted candidate reserves one probe. A full
run reserves 25 probe reservations and returns `validation_result: pending` for each.

## Open assumptions

| Assumption | Status | Effect if wrong |
|---|---|---|
| `maxTries: 3` with `waitBetweenTries: 2000` is three attempts with a fixed pause | Unverified assumption; not verified against n8n documentation | The attempt arithmetic moves; the configured values do not |
| `neverError: true` passes a non-2xx response to `Classify candidate` as data | Unverified assumption | 429, 503 and 401 would be retried three times before being recorded |
| `$getWorkflowStaticData('global')` survives between the loop iterations of one execution | Unverified assumption | `sd.candidate_current` and `sd.discovery_results` would not accumulate and the report would be empty |
| One manual run per day is a plausible operator cadence | Unverified assumption; the file has no schedule | Only the worked monthly example moves; the per-run count does not |
