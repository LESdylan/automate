# Source discovery

Automatic source discovery turns authorized candidate inputs into validated job sources. It is
optional and **off by default** (`source_discovery.enabled: false`). It never crawls, never fetches
a candidate URL to decide whether to accept it, and never spends the job-collection allowance. It is
the first capability switched off when the governor leaves `NORMAL`.

The feature is implemented in `internal/application/sourcediscovery`. Candidates are persisted as
`sources.Source` rows in the states `pending`, `validated` and `rejected`, reusing the existing
`SourceStore`; no new store or port was required. `FailureCount` holds the validation attempt count
and `NextScheduledAt` holds the retry backoff. Activation resets both and hands the row to normal
collection.

## Inputs

All inputs are authorized; none is crawled.

| Input | Mechanism | Bounds |
|---|---|---|
| User-submitted companies | `POST /v1/sources/candidates` (existing) and the bot command `/suggest <url or provider:token>` | `/suggest` is available to every allowed user; it only stores a `pending` candidate |
| Operator lists | `source_discovery.candidate_files`, read from disk into an in-memory queue at startup | at most 5 files, at most 1,000 lines each, one URL or `provider:token` per line |
| First-seen job URLs | job collection reports the application and canonical URLs of a job it stores for the first time; those that point at a supported board of a different company token are kept in memory | at most 100 `(provider, token)` pairs; further pairs are dropped; a job seen again is not reported |

Startup makes no store call for candidates. Both in-memory queues are drained only by the
`source-discovery` step, only in `NORMAL`, at most `source_discovery.max_intake_per_tick` (default 5)
entries per tick in total, operator lines first. In any other mode the queues are left untouched. An
entry leaves its queue once it has been processed; a store failure keeps it for the next tick. An
unrecognized, duplicate or refused entry is dropped. The queues do not survive a restart: files are read
again, and unprocessed job URLs are lost.

Reporting a job URL only records in memory. It returns no error and makes no store or network call, so it
cannot fail job collection.

Deduplication is by source ID (`provider:token`) against every existing source and candidate state
(`active`, `backoff`, `open`, `half_open`, `disabled`, `pending`, `validated`, `rejected`). A duplicate
submission returns the existing state and does not write. New submissions beyond
`source_discovery.max_pending` (default 200) are refused with a clear message.

## Recognition rule

`Recognize` is a pure function from the candidate text to `(provider, token)` or a rejection. It never
requests the URL. It accepts only the exact hosts below over `https`, and the `provider:token` form for
`greenhouse`, `lever` and `ashby`.

| Candidate host | Provider | Token position |
|---|---|---|
| `boards.greenhouse.io` | greenhouse | first path segment |
| `job-boards.greenhouse.io` | greenhouse | first path segment |
| `boards-api.greenhouse.io` | greenhouse | segment after `/v1/boards/` |
| `jobs.lever.co` | lever | first path segment |
| `jobs.eu.lever.co` | lever | first path segment |
| `jobs.ashbyhq.com` | ashby | first path segment |

Rejections: any scheme other than `https`; user info; a port; an IP literal; a host that is not exactly
one of the names above (look-alike suffixes, prefixes, subdomains and TLDs are rejected); a query or
fragment; any percent-encoding in the path (including encoded slashes and dots); a backslash; more than
one token segment; and any token that fails `sources.NewID` (charset `A-Z a-z 0-9 _ -`, length 1–64).
Hosts are matched case-insensitively and tokens are lowercased. An RSS candidate is never recognized:
feeds enter only through the operator registry.

## Validation budget

The tick step `source-discovery` runs **after** job collection. In `NORMAL` it first drains the intake
queues, then validates at most
`source_discovery.max_validations_per_tick` (default 1) due `pending` candidates. Each validation is one
fetch through the provider adapter's normal path: the same fetch client, the same per-host limits and
the same SSRF guard as collection. The candidate URL itself is never requested; only the provider's
documented board endpoint is fetched.

| Resource | Period | Limit | Charged by |
|---|---|---|---|
| `source_validation_requests` | day | `source_discovery.max_per_day` (default 20) | source discovery only |
| `http_requests` | month | `governor.limits` | job collection only |

The validation reserves and settles **only** `source_validation_requests`; it adds nothing to the tick's
`http_requests` counters. Discovery therefore cannot spend the collection allowance, and exhausting the
discovery limit stops further validations while collection keeps its own budget. The governor applies its
standard 90% cutoff to the dedicated resource:

```
effective daily validations = max_per_day × cutoff_basis_points / 10000
                            = 20 × 9000 / 10000 = 18
```

### Store access per tick

Outside `NORMAL` the step returns before any store call. In `NORMAL` it makes these calls, even when
nothing is queued:

| Work | Store calls |
|---|---|
| Each queued entry, at most `max_intake_per_tick` | one source read; for a new candidate also a listing of sources up to the pending limit, one company read, and at most one company write and one source write |
| Finding due candidates, once per tick | a listing of every source, 100 per page, because pending candidates live in the store |
| Each validation, at most `max_validations_per_tick` | one source write and, on a final outcome, one event write; with `auto_activate`, also a listing of sources up to the active-source cap |

All of it runs inside the tick, after the tick's worst-case cost is reserved and before the measured cost
is committed. With the DynamoDB driver the consumed read and write units are therefore part of the tick's
`dynamodb_read_units` and `dynamodb_write_units`. The validation reservation is separate and covers only
`source_validation_requests`.

Outcomes of a validation fetch:

| Outcome | Result |
|---|---|
| Well-formed list, even empty (or `304`) | `validated`, or `active` when `auto_activate` is true |
| Not found, malformed, forbidden, blocked, too large | `rejected` with the reason; not retried |
| Transient failure | stays `pending` with a backoff; at most 3 attempts, then `rejected` |

The retry backoff after attempt `n` is `1h × 2^(n-1)` (1h after the first failure, 2h after the second).
A candidate whose third attempt still fails transiently is rejected as exhausted. An activated source is
set to `active`, enabled, normal priority, with `baseline_complete: false`, so its first collection sync is
a silent baseline like any other source. Activation is refused while the number of enabled sources is at
`discovery.max_sources`.

## Approval flow

Activation is automatic only when `source_discovery.auto_activate` is true (default false). Otherwise a
validated candidate waits as `validated` until an admin acts. Admins are the Telegram user IDs in
`telegram.admin_user_ids`.

| Configuration | Result |
|---|---|
| An admin who is not in `telegram.allowed_user_ids` | configuration error: the bot would ignore that user |
| `enabled: true`, `auto_activate: false`, no admin | configuration error: nobody could approve |
| `enabled: false` | `/suggest`, `/approve` and `/reject` answer "Source discovery is not configured." to every allowed user and store nothing |

| Command | Who | Effect |
|---|---|---|
| `/suggest <url or provider:token>` | every allowed user | stores a `pending` candidate; cannot activate |
| `/approve <source id>` | admin | `validated` → `active` (subject to the active-source cap) |
| `/reject <source id> [reason]` | admin | `pending`/`validated` → `rejected` |
| `/sources` | admin sees `pending` and `validated` candidates; other users see only real sources | visibility |

```mermaid
stateDiagram-v2
    [*] --> pending: submit / operator file / first-seen job URL
    pending --> validated: well-formed board, auto_activate off
    pending --> active: well-formed board, auto_activate on
    pending --> rejected: not found / malformed / forbidden / exhausted
    pending --> pending: transient failure, backoff, max 3 attempts
    validated --> active: admin /approve
    validated --> rejected: admin /reject
    active --> [*]
    rejected --> [*]
```

Events: a validated or activated candidate emits `source.discovered`; a rejected one emits `source.failed`
with the reason.

## Degradation order

The step runs only in governor mode `NORMAL`. In `OPTIMIZED` and every more restrictive mode it does
nothing, reserves nothing and reports itself skipped. Discovery is therefore disabled before collection is
reduced: at `OPTIMIZED` collection still fetches due sources (at doubled normal/low intervals) while
discovery is already off.

| Mode | Source discovery | Job collection |
|---|---|---|
| `NORMAL` | validates due candidates | normal |
| `OPTIMIZED` | skipped | normal/low intervals doubled |
| `RESTRICTED` | skipped | low tier skipped |
| `CRITICAL` | skipped | high tier only |
| `PAUSED` | skipped | stopped |

```mermaid
flowchart LR
    control --> discovery["discovery: job collection"]
    discovery --> sd["source-discovery: NORMAL only"]
    sd --> notify
    notify --> heartbeat
```

## Deliberately absent

- Crawling of any kind.
- Fetching a candidate URL to decide whether to accept it; recognition is from the URL text alone.
- Public directory scraping.
- Automatic RSS discovery; feeds enter only through the operator registry.
- Spending the job-collection allowance; discovery uses a separate daily resource.

## Open assumptions

- Unverified assumption — the validation backoff base of one hour, doubling per attempt, is a chosen
  default, not a provider-documented value.
- Unverified assumption — a Lever candidate recognized from `jobs.eu.lever.co` is validated through the
  configured Lever base URL; the adapter selects the EU endpoint only when no base URL is configured.
- Unverified assumption — the public board host names are the recognition targets specified for this
  feature; their long-term stability is not verified here. The validation endpoints themselves are the
  documented provider APIs ([Greenhouse](https://boards-api.greenhouse.io),
  [Lever](https://api.lever.co), [Ashby](https://api.ashbyhq.com)).
