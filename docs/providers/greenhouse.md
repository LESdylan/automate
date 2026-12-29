# Greenhouse

## Access

Use the [Greenhouse Job Board API](https://docs.greenhouse.io/job-board.html) for one validated board token. GET requires no authentication. Fetch `GET https://boards-api.greenhouse.io/v1/boards/{board_token}/jobs?content=true` once per synchronization. Do not fetch individual jobs in the tick.

## Fields used

Evidence is either documented by the [Job Board API](https://docs.greenhouse.io/job-board.html) or observed live on 2026-12-29, one public board. A live observation confirms that a field exists and carries the stated JSON type; it does not make the field documented.

| Field | Evidence | Use |
|---|---|---|
| `id` | Documented | Posting identity |
| `title` | Documented | Job title |
| `location.name` | Documented | Location |
| `absolute_url` | Documented | Listing and application link |
| `updated_at` | Documented | Provider update time |
| `language` | Documented | Posting language |
| `content` | Documented with `content=true` | Description |
| `departments[].name` | Documented with `content=true`; observed live on 2026-12-29, one public board | First name is the department; every name is appended to the description |
| `offices[].name` | Documented with `content=true`; observed live on 2026-12-29, one public board | Appended to the description |
| `first_published` | Documented for single-job retrieval only; observed live on 2026-12-29, one public board in the list | Publication time |
| `internal_job_id`, `requisition_id`, `metadata` | Documented | Ignored for identity and scoring |

`ai_disclaimer`, `ai_opt_out_request_url`, `application_deadline`, `company_name`, `data_compliance`, `include_ai_disclaimer` and `education` are present in the live shape and are not read.

## Mapping to the canonical job

| Evidence | Canonical value |
|---|---|
| `id` | Required external ID as text. Combine with source ID for the [job ID](../architecture/domain-and-data.md#domain-model). |
| `title`, `location.name` | Preserve title and explicit location. Leave ambiguous country and remote eligibility unknown. |
| `absolute_url` | Used as both the listing and the application link. The canonical URL is built from the listing. No inferred submission endpoint. |
| `first_published` | Publication time, parsed as RFC 3339 with a numeric offset. Absent, null or unparsable means unknown. |
| `updated_at` | Provider update time only, parsed the same way. |
| `departments[0].name` | Department, which the normalizer stores as the job category. No department means unknown. |
| `content`, then department and office names | Description, joined with newlines and passed through without interpretation. |
| `language` and permitted listing text | Select the lexicon. Posting language alone cannot establish a required language. Hash normalized content, extract explicit requirements and keep at most a permitted 1 KB excerpt. |

Use the registered company. Record observation times from completed synchronization and notification time from delivery. The list returns no salary, no structured employment type, no work arrangement and no country code, so pay, employment type, remote policy and country stay unknown unless the description text states them.

## Limits and politeness

[Greenhouse](https://docs.greenhouse.io/job-board.html) allows for rate limiting for traffic and security reasons. Numeric limits and pagination are not documented. Reject an incomplete list before expiring jobs.

Apply the [shared fetch contract](README.md#provider-adapter-contracts). Use HTTPS, validate every dial, allow at most three same-host redirects and charge every attempt. The local bucket allows two requests/s per host with burst four across boards. Use at most eight concurrent requests globally, 10 s per request, 8 MB per body and two retries with full jitter. Respect Retry-After across the host. Open the source breaker after five consecutive failures. Use conditional requests only with supplied validators, otherwise compare body hashes.

## Open assumptions

- Unverified assumption — effective GET limits, ETag and Last-Modified support and completeness of the unpaginated list need verification.
- Unverified assumption — the [API reference](https://docs.greenhouse.io/job-board.html) documents `first_published` on single-job retrieval only. It was present on every job of one live list on 2026-12-29. Whether every board returns it in the list is unverified; a board that omits it leaves publication unknown.
- Unverified assumption — `departments` and `offices` were observed in the live list with `content=true`. Their presence without `content=true` is unverified.
- Unverified assumption — confirm board-specific access, excerpt rights, link suitability, coverage, cost, reliability, data quality and discovery latency before relying on them.
