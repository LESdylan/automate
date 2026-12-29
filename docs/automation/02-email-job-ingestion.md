# 02-email-job-ingestion

Source: [`automation/n8n/workflows/02-email-job-ingestion.json`](../../automation/n8n/workflows/02-email-job-ingestion.json).
Contract: [`api/openapi.yaml`](../../api/openapi.yaml). See the [folder README](README.md) for import,
activation, environment variables and the licence note.

## Purpose

Read one authorized mailbox, extract job postings that point at a Greenhouse, Lever or Ashby board, and
submit each posting to the backend. A posting whose source is not registered becomes a source candidate
instead. Messages with at least one accepted posting are marked read; the rest stay unread for review.

## Trigger

| Node | Type | Setting in the file |
|---|---|---|
| `Mailbox schedule` | `n8n-nodes-base.scheduleTrigger` 1.2 | `rule.interval[0]` = `field: minutes`, `minutesInterval: 15` |

## API operations

| Node | Method and path | `operationId` | Notes |
|---|---|---|---|
| `Ingest posting` | `POST {{ $env.JOBRADAR_BASE_URL }}/v1/jobs` | `ingestJobs` | Body `{source_id, postings: [posting]}`, one posting per call; header `Idempotency-Key: <message_id>` |
| `Propose candidate` | `POST {{ $env.JOBRADAR_BASE_URL }}/v1/sources/candidates` | `proposeSourceCandidates` | Body `{candidates: [{provider, token}]}`; header `Idempotency-Key: candidate:<source_id>:<message_id>` |

`Propose candidate` runs only when `Classify ingest` saw status 404 with `error.code` equal to
`source_not_found`. `Split postings` and `Split reads` both use `batchSize: 1`, so one posting and one
message are processed at a time.

Two non-backend operations use the Gmail node: `Read mailbox` (`resource: message`, `operation: getAll`,
`returnAll: false`, `limit: 25`, `simple: true`, `includeSpamTrash: false`) and `Mark read`
(`operation: markAsRead`).

`Extract postings` accepts only URLs matching
`https://(boards.greenhouse.io|jobs.lever.co|jobs.ashbyhq.com)/([A-Za-z0-9_-]{1,64})/(?:jobs/)?([A-Za-z0-9-]+)`,
at most 10 per message. It builds `source_id` as `provider + ':' + token.toLowerCase()`, sets `title`
from the subject truncated to 512 characters and `excerpt` from the whitespace-collapsed body truncated
to 1024 characters, and sets every other posting field to `null`. No arbitrary URL source is created.

## Input and output schema

| Direction | Schema |
|---|---|
| `ingestJobs` request | `components.schemas.IngestRequest` — `source_id` matching `^(greenhouse\|lever\|ashby):[a-z0-9_-]{1,64}$`, `postings` 1..50 of `components.schemas.IngestPosting` |
| `ingestJobs` response | `components.schemas.IngestResult` — `results[]` of `IngestResultItem` with `external_id`, `job_id`, `status` in `created, updated, unchanged, rejected`, `reason` |
| `proposeSourceCandidates` request | `components.schemas.SourceCandidatesRequest` — `candidates` 1..25 of `SourceCandidate` (`provider`, `token`, optional `company_name`) |
| `proposeSourceCandidates` response | 202, `components.schemas.SourceCandidatesResult` — `candidates[]` of `SourceCandidateResult` with `source_id`, `provider`, `token`, `validation_result` in `pending, valid, invalid`, `state`, `reason` |
| Resulting event | [`api/schemas/source.discovered.json`](../../api/schemas/source.discovered.json), example [`api/examples/source.discovered.json`](../../api/examples/source.discovered.json) |
| Errors | `components.schemas.Error` |

The node sends one posting per request, so the 50-posting maximum is never reached. The excerpt limit in
`IngestPosting` is 1024 characters, which matches the truncation in `Extract postings`.

## Credential setup

| Credential name | Type | Used by |
|---|---|---|
| `jobradar-bearer` | `httpHeaderAuth` | `Ingest posting`, `Propose candidate`. Header `Authorization`, value `Bearer <token>` |
| `jobradar-mailbox` | `gmailOAuth2` | `Read mailbox`, `Mark read` |

| Variable | Used by | Fallback in the file |
|---|---|---|
| `JOBRADAR_BASE_URL` | both HTTP nodes | none |
| `JOBRADAR_MAILBOX_QUERY` | `Read mailbox` `filters.q` | `'is:unread label:job-alerts'` |

Authorize only the mailbox the operator owns. The workflow never sends mail and never applies to a job.

## Retry limits

| Node | `retryOnFail` | `maxTries` | `waitBetweenTries` | `options.timeout` |
|---|---|---|---|---|
| `Read mailbox` | `true` | 3 | 2000 ms | not set |
| `Ingest posting` | `true` | 3 | 2000 ms | 10000 ms |
| `Propose candidate` | `true` | 3 | 2000 ms | 10000 ms |
| `Mark read` | `true` | 3 | 2000 ms | not set |

Three attempts per node, one initial attempt and two retries, with a fixed 2000 ms pause. Every node
sets `onError: continueRegularOutput` and `alwaysOutputData: true`. Both HTTP nodes set
`fullResponse: true` and `neverError: true`, so a non-2xx status reaches the classifying Code node as
data. A validation refusal is not retried by the workflow: `Classify ingest` records it and moves on.

## Idempotency strategy

| Mechanism | Implementation in the file |
|---|---|
| Message deduplication inside a run | `Extract postings` keeps a `seen` map keyed by the lowercased `message-id` header, falling back to the Gmail message id |
| Write key | `Idempotency-Key` is the mail `Message-ID`. `api/openapi.yaml` states that a replay with the same key is a no-op |
| Deterministic job identity | `ingestJobs` states that the backend job id is deterministic, so re-submitting the same posting is a no-op |
| Candidate key | `candidate:<source_id>:<message_id>`, derived from `sd.ingest_current` |
| Read marking | `Collect reads` keeps only messages whose result was `ingested` or `candidate`. A rejected message stays unread and is picked up by the next run |
| Across runs | The mailbox query selects unread messages, so a marked-read message is not fetched again |

## Example request and response

`ingestJobs` request body, copied from `api/openapi.yaml`, example `onePosting`:

```json
{
  "source_id": "greenhouse:orbit",
  "postings": [
    {
      "external_id": "123456",
      "title": "Senior Backend Engineer",
      "listing_url": "https://boards.greenhouse.io/orbit/jobs/123456",
      "apply_url": "https://boards.greenhouse.io/orbit/jobs/123456",
      "excerpt": "Backend engineering role building distributed services in Go. Synthetic example text.",
      "locations": ["Berlin", "Germany"],
      "remote": false,
      "workplace_type": "hybrid",
      "employment_type": "full_time",
      "language": "english",
      "published_at": null,
      "provider_updated_at": "2026-01-01T00:00:00Z",
      "salary_min": null,
      "salary_max": null,
      "currency": null,
      "salary_period": null
    }
  ]
}
```

`ingestJobs` 200 response, copied from the same example:

```json
{
  "results": [
    {
      "external_id": "123456",
      "job_id": "3f9a1c04b7e25d8a6c10f4b9e27d3a58",
      "status": "created",
      "reason": null
    }
  ]
}
```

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

The contract example carries extracted values. `Extract postings` sends `null` for `locations`,
`remote`, `workplace_type`, `employment_type`, `language`, `published_at`, `provider_updated_at` and the
four salary fields, because it reads only the URL, the subject and the body text. All values are
synthetic test data.

## Failure behaviour

| Condition | Behaviour in the file |
|---|---|
| Backend 429 on ingest | `Classify ingest` returns `status: 'rejected'` with `reason` `quota_exceeded` or `rate_limited`. `Record result` stores it and the loop continues. The message is not marked read. The contract marks the refusal final for this run; no node reads `Retry-After` |
| Backend 503 | Same path, `reason` `paused`. No operation here resumes the system |
| Backend 401 | Same path, `reason` `unauthorized`. No node refreshes the credential |
| Backend 404 `source_not_found` | The only refused status that continues: `Candidate?` routes to `Prepare candidate` and `Propose candidate` |
| Backend 404 other code | `reason` is that code, the posting is recorded as rejected and no candidate is proposed |
| Candidate proposal refused | `Classify candidate` returns `status: 'rejected'` with the error code; the row is recorded and the message stays unread |
| Network error or 10 s timeout | The node retries up to three attempts, then emits an item with `error`. The classifier uses status 0 and `transport_error`, records `rejected`, and leaves the message unread |
| Mailbox read fails | `Extract postings` sees `m.error` and returns `{empty: true}`; `Empty mailbox?` ends the run at `Done` with no backend request |
| Mark read fails | `Mark read` exhausts its retries and emits an error item; the loop continues. The message stays unread and is submitted again, where the deterministic job id and the `Idempotency-Key` make the repeat a no-op |
| n8n offline | No polling happens. Mail stays unread and nothing is submitted. The backend continues to discover jobs on its own |

## Resource cost

Counted from the nodes: two `httpRequest` nodes and two Gmail nodes. Let `M` be the messages returned
(`M ≤ 25`), `P` the extracted postings (`P ≤ 10 × M`, so `P ≤ 250`), `C` the postings whose source is
unregistered (`C ≤ P`) and `R` the distinct messages with an accepted result (`R ≤ M`).

| Quantity | Per run |
|---|---|
| Backend HTTP requests | `P + C` |
| Gmail requests | `1 + R` |
| Backend requests, empty mailbox | `0 + 0 = 0` |
| Gmail requests, empty mailbox | `1 + 0 = 1` |
| Backend requests, one posting for a registered source | `1 + 0 = 1` |
| Gmail requests, one posting for a registered source | `1 + 1 = 2` |
| Backend requests, upper bound | `250 + 250 = 500` |
| Gmail requests, upper bound | `1 + 25 = 26` |

The schedule is every 15 minutes.

| Quantity | Arithmetic | Result |
|---|---|---|
| Runs per day | (60 / 15) × 24 = 4 × 24 | 96 |
| Runs per month | 96 × 31 | 2,976 |
| Gmail reads per month, idle mailbox | 2,976 × 1 | 2,976 |
| Backend requests per month, idle mailbox | 2,976 × 0 | 0 |
| Backend requests per month, one registered posting per run | 2,976 × 1 | 2,976 |
| Gmail requests per month, one registered posting per run | 2,976 × 2 | 5,952 |
| Backend requests per month, upper bound | 2,976 × 500 | 1,488,000 |
| Backend attempts per run, upper bound with every node exhausting its retries | 500 × 3 | 1,500 |

The upper bounds count nodes, not a plan. `api/openapi.yaml` states that HTTP and write cost is reserved
before the write and that a governor refusal is final for the run, so a run that asks for more than the
remaining capacity is refused instead of issuing those requests.

Governor units, from the operation descriptions: one source lookup and at most one write per posting,
with no write for an unchanged posting, and a probe reservation per proposed candidate before any fetch.

## Open assumptions

| Assumption | Status | Effect if wrong |
|---|---|---|
| `maxTries: 3` with `waitBetweenTries: 2000` is three attempts with a fixed pause | Unverified assumption; not verified against n8n documentation | The attempt arithmetic moves; the configured values do not |
| `neverError: true` passes a non-2xx response to the classifier as data, so 429, 503 and 401 are recorded rather than retried by the node | Unverified assumption | Those statuses would be retried three times before being recorded |
| The Gmail node returns the `Message-ID` header in the shape `Extract postings` reads | Unverified assumption | The fallback is the Gmail message id, which changes the `Idempotency-Key` value but not the deduplication logic |
| `$getWorkflowStaticData('global')` survives between executions | Unverified assumption | `sd.ingest_results` would not accumulate and no message would be marked read |
