# Ashby

## Access

For a validated board name use `GET https://api.ashbyhq.com/posting-api/job-board/{JOB_BOARD_NAME}?includeCompensation=true` from the [Ashby public job posting API](https://developers.ashbyhq.com/docs/public-job-posting-api). Plan one list request per synchronization. Authentication requirements are not documented in the supplied evidence. Verify access before activation.

## Fields used

| [Ashby fields](https://developers.ashbyhq.com/docs/public-job-posting-api) | Use |
|---|---|
| `jobUrl`, `applyUrl`, `isListed` | Listing identity fallback, application link and visibility |
| `title`, `department`, `team`, `employmentType` | Role and employment evidence |
| `location`, `secondaryLocations`, `address`, `isRemote`, `workplaceType` | Location and work arrangement evidence |
| `descriptionPlain`, `descriptionHtml` | Prefer plain text, otherwise extract inert text. Never execute embedded content. |
| `publishedAt`, `compensation` | Publication and explicitly disclosed pay |

## Mapping to the canonical job

| Evidence from the [posting API](https://developers.ashbyhq.com/docs/public-job-posting-api) | Canonical value |
|---|---|
| Optional undocumented `id`, otherwise `jobUrl` | Use a present usable ID, otherwise the original job URL as external ID. Fail the snapshot if neither is usable. Scope by source for the [job ID](../architecture/domain-and-data.md#domain-model). |
| `isListed` | Exclude explicitly unlisted jobs from alerts. Hold unknown visibility for review. |
| `applyUrl`, `jobUrl` | Prefer the validated direct application link, otherwise the validated listing. Canonicalize a copy. |
| `title`, `employmentType` and location evidence | Preserve role, type and explicit locations. Infer no country eligibility from `isRemote` alone. Conflicting arrangements remain unknown. |
| Description evidence | Extract explicit skills, experience and languages, hash content and retain at most a permitted 1 KB excerpt. |
| `publishedAt` | Parse publication only. Provider update remains unknown. Observations and delivery use independent local times. |
| `compensation` | Map each disclosed minimum, maximum, currency and period independently. Leave ambiguous values unknown. |

Use the registered company. Preserve distinct source identities if a newly present ID changes the external key. Apply URL deduplication before alerting.

## Limits and politeness

Numeric limits and pagination are not documented in the [API reference](https://developers.ashbyhq.com/docs/public-job-posting-api). Reject truncated responses without expiring absent memberships.

Apply the [shared fetch contract](README.md#provider-adapter-contracts). Use HTTPS, validate every dial, allow at most three same-host redirects and charge every attempt. The local bucket allows two requests/s per host with burst four across boards. Use at most eight concurrent requests globally, 10 s per request, 8 MB per body and two retries with full jitter. Respect Retry-After across the host. Open the source breaker after five consecutive failures. Use conditional requests only with supplied validators, otherwise compare body hashes.

## Open assumptions

- Unverified assumption — `id` presence and stability are undocumented. Verify `jobUrl` stability and compensation structure with fixtures.
- Unverified assumption — verify authentication, reuse rights, complete single-response coverage, effective rate limits, ETag and Last-Modified support.
- Unverified assumption — cost, data quality, reliability and discovery latency require measurement or confirmation.
