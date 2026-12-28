# Greenhouse

## Access

Use the [Greenhouse Job Board API](https://docs.greenhouse.io/job-board.html) for one validated board token. GET requires no authentication. Fetch `GET https://boards-api.greenhouse.io/v1/boards/{board_token}/jobs?content=true` once per synchronization. Do not fetch individual jobs in the tick.

## Fields used

The [list and detail field definitions](https://docs.greenhouse.io/job-board.html) determine which evidence the adapter can use.

| List evidence | Use |
|---|---|
| `id`, `title`, `location`, `absolute_url` | Posting identity, display text and original listing link |
| `updated_at`, `language` | Provider update and posting language |
| `content=true` | Include description, departments and offices for transient extraction. Omit unneeded text. |
| `internal_job_id`, `requisition_id`, `metadata` | Ignore for identity and scoring. |

## Mapping to the canonical job

| Evidence from the [API](https://docs.greenhouse.io/job-board.html) | Canonical value |
|---|---|
| `id` | Required external ID as text. Combine with source ID for the [job ID](../architecture/domain-and-data.md#domain-model). |
| `title`, `location` | Preserve title and explicit location. Leave ambiguous country and remote eligibility unknown. |
| `absolute_url` | Use as the original employer link when valid. Derive a canonical URL for comparison. No inferred submission endpoint. |
| `updated_at` | Set provider update time only. `first_published` is detail-only, so publication stays unknown. |
| `language` and permitted listing text | Select the lexicon. Posting language alone cannot establish a required language. Hash normalized content, extract explicit requirements and keep at most a permitted 1 KB excerpt. |

Use the registered company. Record observation times from completed synchronization and notification time from delivery. Leave unsupported pay and qualifications unknown.

## Limits and politeness

[Greenhouse](https://docs.greenhouse.io/job-board.html) allows for rate limiting for traffic and security reasons. Numeric limits and pagination are not documented. Reject an incomplete list before expiring jobs.

Apply the [shared fetch contract](README.md#provider-adapter-contracts). Use HTTPS, validate every dial, allow at most three same-host redirects and charge every attempt. The local bucket allows two requests/s per host with burst four across boards. Use at most eight concurrent requests globally, 10 s per request, 8 MB per body and two retries with full jitter. Respect Retry-After across the host. Open the source breaker after five consecutive failures. Use conditional requests only with supplied validators, otherwise compare body hashes.

## Open assumptions

- Unverified assumption — effective GET limits, ETag and Last-Modified support and completeness of the unpaginated list need verification.
- Unverified assumption — confirm board-specific access, excerpt rights, link suitability, coverage, cost, reliability, data quality and discovery latency before relying on them.
