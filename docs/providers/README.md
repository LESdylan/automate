# Recruitment providers

## Verified recruitment provider analysis

Each row cites the source for all documented properties. The identifier selects the adapter. The token selects one employer board. “not documented” means the supplied evidence does not establish a value.

| Identifier | Access method | Authentication | Terms and restrictions | Rate limits | Pagination | Publication timestamp availability | Expected discovery latency | Reliability | Data quality | Cost | Coverage |
|---|---|---|---|---|---|---|---|---|---|---|---|
| [Greenhouse](https://docs.greenhouse.io/job-board.html) `greenhouse` | Job Board API, GET jobs with `content=true` | None for GET | Traffic and security throttling possible. Reuse terms not documented | Numeric limit not documented | not documented | `first_published` on detail only. List has `updated_at`, no publication time | not documented | not documented | not documented | not documented | Board token, market coverage not documented |
| [Lever](https://github.com/lever/postings-api/blob/master/README.md) `lever` | Postings API, global or EU site, GET JSON | No key for GET | Reuse terms not documented | GET not documented. Two application POSTs/s applies only to submissions | `skip` and `limit` | not documented | not documented | not documented | not documented | not documented | Site, market coverage not documented |
| [Ashby](https://developers.ashbyhq.com/docs/public-job-posting-api) `ashby` | Job board GET with `includeCompensation=true` | not documented | not documented | not documented | not documented | `publishedAt` | not documented | not documented | not documented | not documented | Named board, market coverage not documented |
| [Workable](https://workable.readme.io/reference/jobs-1) `workable` | Widget accounts GET with `details=true` on `apply.workable.com` (observed 2027-01-01 redirect target) | No key | not documented | not documented | not documented | `published_on` (date only, observed 2027-01-01) | not documented | not documented | not documented | not documented | Subdomain, market coverage not documented |
| [Himalayas](https://himalayas.app/api) `himalayas` | Remote job search GET on `himalayas.app/jobs/api/search` | No key | `applicationLink` unchanged, visible source link to Himalayas, remove departed jobs | 4 h cache (`s-maxage=14400`, probed 2027-01-02) | `page` (1-based, 20 jobs/page; page 1 only) | `pubDate` (unix seconds) | not documented | not documented | not documented | Free (no key) | Remote jobs |

Use [Greenhouse](greenhouse.md), [Lever](lever.md), [Ashby](ashby.md) and [Workable](workable.md) for verified employer boards, and [Himalayas](himalayas.md) for remote search driven by the primary user's `/keys`. Operator-configured [RSS and Atom feeds](rss.md) are an optional provider, `rss`. Prefer the employer listing and direct application link. Require an access review before activation. Omit excerpts unless retention is permitted and never redistribute descriptions without permission. A polling interval is a scheduling target. Measure discovery delay as `firstObservedAt − publishedAt` only where publication is verified. Record notification delay separately as `notifiedAt − firstObservedAt`.

## Provider adapter contracts

The application owns the port. Inject a shared client, approved host configuration, clock, bounded retry policy and governor-backed request budget into each adapter. Fetch once per board across all interested users. Return transient evidence for normalization, never a stored response body.

```go
type Provider interface {
	Fetch(ctx context.Context, source Source, cacheState CacheState) (postings []Posting, newCacheState CacheState, notModified bool, stats FetchStats, err error)
}

type Source struct {
	ID, CompanyID, Provider, Token, Host string
	Restrictions                         []string
}

type PageCache struct {
	ETag, LastModified, BodyHash *string
}

type CacheState struct {
	Pages        map[string]PageCache
	SnapshotHash *string
}

type Posting struct {
	ExternalID                               string
	Title, ListingURL, ApplyURL, Description *string
	Locations                                *[]string
	Remote, Listed                           *bool
	WorkplaceType, EmploymentType, Language  *string
	PublishedAt, ProviderUpdatedAt           *time.Time
	Compensation                             json.RawMessage
}

type FetchStats struct {
	Requests, BytesIn, BytesOut int64
}

type FetchError struct {
	Provider   string
	Kind       Kind
	RetryAfter time.Duration
	Err        error
}
```

`Source` is the fetch projection of [JobSource](../architecture/domain-and-data.md). Validate the token against `^[A-Za-z0-9_-]{1,64}$` and check `ID = lowercase(provider + ":" + token)`. Preserve token spelling for the request. Resolve the host from approved configuration only. Nil means unknown. Keep raw compensation only during decoding. Wrap the cause with `%w`. All four adapters return the one shared error type `fetcherr.Error` from `internal/infrastructure/providers/fetcherr`; it holds the provider name, the kind, the host cooldown as a `RetryAfter` duration rather than a wall-clock instant, and the cause. `fetcherr.KindOf(err)` and `fetcherr.RetryAfter(err)` read them through the error chain. A blocked destination is reported as `forbidden`.

1. Admit only HTTPS to the adapter's allowlist. Check every dial for private, loopback and link-local addresses. Revalidate each redirect, allowing at most three on the same host. Share eight concurrent request slots and a bucket per hostname with refill two requests/s and burst four.
2. Charge each network attempt before dispatch against the tick reservation. Bound each request by the earlier of 10 s and the remaining context deadline. Reject bodies above 8 MB, including decoded content. Count requests, downloaded bytes and request bytes on every exit, including failures. `Requests` counts every attempt sent, retries included; `BytesIn` counts every body byte read, including the bodies of failed attempts and the part read before a size-limit failure; `BytesOut` is the request-line and header size estimated from the request as built, summed over all attempts. A request refused before dispatch reports zero for all three.
3. Key validators by exact request including pagination. Send `If-None-Match` and `If-Modified-Since` only for supplied ETag and Last-Modified values. Compare body hashes when validators are absent. An unchanged page needs a prior complete baseline. For a changed paginated board, refetch any unchanged pages without validators if needed to assemble the full snapshot within budget.
4. Return `notModified=true` only for a complete unchanged board. An empty successful changed list means complete absence. On any failure return no usable postings, the old cache, false, stats and an error. Publish the new cache only after durable synchronization. Pass measured usage to the governor even when synchronization fails.

| Kind | Adapter classification policy | Scheduler action |
|---|---|---|
| `not_found` | 404 for board | No immediate retry. Flag token for review. |
| `rate_limited` | 429 | Apply Retry-After to the entire host. Defer when it cannot fit. |
| `too_large` | Body above cap or pagination cannot finish within the page cap | Abort snapshot and flag for review. |
| `malformed` | Invalid JSON, incompatible shape or no usable identity | Reject entire snapshot. Preserve baseline. |
| `transient` | Timeout, temporary transport failure or 5xx | Retry only inside the remaining budget. |
| `forbidden` | 401, 403 or destination policy violation | Block until access or configuration is reviewed. |

Retry only transient failures and rate limits whose cooldown fits. Use at most two retries per request, so `attempts ≤ 1 + 2 = 3` before separately counted redirects. For retry number `n` draw full jitter uniformly from zero to `min(remaining time, configured delay × 2^(n−1))`. Never shorten a host cooldown. Propagate cancellation immediately. Defer exhausted work and count failed synchronizations once per source. Open the breaker at five consecutive failures. See [scheduling](../architecture/algorithms.md).

Run the following table against each adapter with recorded or synthetic fixtures, a fake transport and resolver, a controlled clock and deterministic jitter. Provider-specific rows apply to the named adapter. No live calls or sleeps.

| Case | Fixture and action | Expected result |
|---|---|---|
| Valid list and empty list | Decode known postings and an explicitly empty board | Exact canonical projection or complete empty snapshot. No implicit defaults for absent facts. |
| Identity | Repeat IDs and inject a conflicting payload for one ID | Collapse identical copies. Reject conflicting copies as malformed. |
| Optional data | Remove optional fields, include unknown properties and hostile text | Preserve unknowns, ignore extra properties, execute nothing. |
| Validators | Replay with server validators and an unchanged response, then equal bytes without validators | Send only supplied validators. Both paths preserve the previous snapshot and report no change. |
| Partial response | Truncate JSON or fail a later page | Return a classified error. No partial success, expiry or cache replacement. |
| Failure mapping | Replay 404, 429 with Retry-After, oversized body, invalid shape, timeout, 5xx and 403 | Match the error table, observe retry and cooldown rules and include all attempt costs. |
| Cancellation | Cancel during read or backoff | Stop immediately, preserve the context error and return measured stats. |
| Destination policy | Invalid token, HTTP, unlisted host, unsafe dial address, cross-host or fourth redirect | Block before the forbidden connection. Never follow listing links. |
| Shared limits | Interleave boards on the same host and exhaust tokens or the reservation | No bypass by redirects, retries or pagination. Return unfinished work to the scheduler. |
| Greenhouse | List with content and update time, no publication evidence | One list request, provider update only, no detail fan-out. |
| Lever | Multiple pages, short final page, then ten full pages without proof of completion | Correct offsets and stable ordering. Both provider clocks remain unknown. Incomplete capped result cannot expire missing jobs. |
| Ashby | With and without an ID, missing both identity fields, optional compensation | Prefer the ID, fall back to job URL, reject missing identity. Map publication independently. Never synthesize pay. |

## Platforms without open access

| Platform | Access decision | Supported route |
|---|---|---|
| LinkedIn | No endpoint is assumed | Official alert emails through n8n |
| Indeed | No endpoint is assumed | Official alert emails through n8n |
| InfoJobs | No endpoint is assumed | Official alert emails through n8n |
| Glassdoor | No endpoint is assumed | Official alert emails through n8n |
| Workday | No endpoint is assumed | Official alert emails through n8n |

This is the supported integration design for the optional n8n phase. Verify authorization and availability first. See [deferred providers](deferred.md). Exclude arbitrary URLs, scraping and automatic submissions.

## Open assumptions

| Scope | Unverified assumption |
|---|---|
| All three boards | Unverified assumption — reuse and storage rights, effective GET limits, ETag and Last-Modified support, discovery latency, reliability, data quality, cost and breadth of coverage are not documented. Verify per board. |
| Greenhouse | Unverified assumption — pagination and numeric throttling are not documented. Verify list completeness. |
| Lever | Unverified assumption — publication time and any `createdAt` semantics are not documented. Verify pagination termination, returned descriptive fields and site region. |
| Ashby | Unverified assumption — authentication, pagination and a stable `id` are not documented. Verify access, response completeness and URL stability. |
| Planning | Unverified assumption — mean body size 150 KB and fetch latency 400 ms need measurement. Neither is a limit. |
| Alert platforms | Unverified assumption — availability, processing permission and message formats for official alerts from each named platform require verification. |
