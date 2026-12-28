# Lever

## Access

The [Lever Postings API](https://github.com/lever/postings-api/blob/master/README.md) documents `https://api.lever.co/v0/postings/` and `https://api.eu.lever.co/v0/postings/`. Choose the configured site host and request `GET /v0/postings/{site}?mode=json&skip=X&limit=Y`. No key is required for GET. Use a validated site token and a configured positive page size.

## Fields used

| [Lever evidence](https://github.com/lever/postings-api/blob/master/README.md) | Use |
|---|---|
| `id` | Posting identity |
| `hostedUrl`, `applyUrl` | Hosted listing and direct application link |
| `workplaceType` | Work arrangement |
| `location`, `commitment`, `team`, `department`, `level`, `group` | Documented filters. Fetch the complete board without these filters. Do not infer returned fields from filter names. |

## Mapping to the canonical job

| Evidence from the [Postings API](https://github.com/lever/postings-api/blob/master/README.md) | Canonical value |
|---|---|
| `id` | Required external ID as text, scoped by source for the [job ID](../architecture/domain-and-data.md#domain-model) |
| `applyUrl`, `hostedUrl` | Prefer the validated application link, otherwise use the validated hosted listing. Preserve the original and canonicalize a copy. |
| `workplaceType` | Map only explicit work arrangements. Eligibility restrictions remain unknown without evidence. |
| No documented timestamp | Publication and provider update times stay unknown. Never substitute first observation. |

Take company and source from registration. Leave unsupported title, location, description, salary and requirements unknown. Hash the available normalized evidence. Record observations locally and notification time only on delivery.

## Limits and politeness

[Lever's two application POSTs per second](https://github.com/lever/postings-api/blob/master/README.md) concern application submissions. This adapter performs only GET. The GET limit is not documented.

Start `skip = 0` and advance by returned count. Under the short-page assumption below, finish when `count < limit`. Reject repeated pages or lack of progress. The local cap is ten pages. Ten full pages without completion evidence leave the snapshot incomplete. With retries the bound before redirects is `10 × (1 + 2) = 30` attempts, subject to the smaller remaining tick budget.

Apply the [shared fetch contract](README.md#provider-adapter-contracts). Use HTTPS, validate every dial, allow at most three same-host redirects and charge every attempt. The local bucket allows two requests/s per host with burst four across boards. Use at most eight concurrent requests globally, 10 s per request, 8 MB per body and two retries with full jitter. Respect Retry-After across the host. Open the source breaker after five consecutive failures. Use conditional requests only with supplied validators, otherwise compare body hashes.

## Open assumptions

- Unverified assumption — verify short-page termination, paging stability, page size, site region, effective GET limits, ETag and Last-Modified support.
- Unverified assumption — an undocumented `createdAt` may appear. Its meaning and publication semantics are unverified. Ignore it. Verify any additional descriptive fields before mapping them.
- Unverified assumption — verify reuse rights, cost, coverage, data quality, reliability and discovery latency per site.
