# Workable

## Access

The [Workable widget API reference](https://workable.readme.io/reference/jobs-1) documents `GET https://www.workable.com/api/accounts/{SUBDOMAIN}?details=true` with no key. Observed on 2027-01-01 (not documented): that URL answers `302` to `https://apply.workable.com/api/v1/widget/accounts/{SUBDOMAIN}?details=true`, so the adapter calls `apply.workable.com` directly. Plan one list request per synchronization.

## Fields used

Evidence is either from the [Workable widget API reference](https://workable.readme.io/reference/jobs-1) or observed live on 2027-01-01. A live observation confirms that a field exists and carries the stated JSON type; it does not make the field documented.

| Field | Evidence | Use |
|---|---|---|
| `shortcode` | Observed live on 2027-01-01 | Posting external ID |
| `title` | Observed live on 2027-01-01 | Job title |
| `url` | Observed live on 2027-01-01 | Listing link |
| `application_url` | Observed live on 2027-01-01 | Application link |
| `department` | Observed live on 2027-01-01 | Department |
| `employment_type` | Observed live on 2027-01-01 | Employment type (`Full-time` observed; other values stay unknown) |
| `telecommuting` | Observed live on 2027-01-01 | Remote evidence (`true` maps to `remote`) |
| `description` | Observed live on 2027-01-01 | HTML description |
| `published_on` | Observed live on 2027-01-01 | Publication date (`YYYY-MM-DD` at 00:00 UTC) |
| `locations[]` | Observed live on 2027-01-01 | Locations (`city`, `region`, `country`, excluding `hidden: true`) and `countryCode` when unambiguous |
| `city`, `state`, `country` | Observed live on 2027-01-01 | Location fallback when `locations[]` yields none |

`name`, top-level `description`, `code`, `shortlink`, `created_at`, `education`, `experience`, `function` and `industry` are present in the observed shape and are not read.

## Mapping to the canonical job

| Evidence | Canonical value |
|---|---|
| `shortcode`, `title` | External ID and title. Jobs missing either `shortcode` or `title` are skipped. Scope by source for the [job ID](../architecture/domain-and-data.md#domain-model). |
| `url`, `application_url` | The application link stays `application_url`. The canonical URL is built from `url` when present, otherwise from `application_url`. |
| `department`, `employment_type` | Preserve department and `employment_type`. Values outside the lexicon remain unknown. |
| `locations[]`, fallback `city`/`state`/`country` | Visible locations in order, deduplicated. `countryCode` is carried when all visible locations share one code. |
| `telecommuting` | `true` sets `Remote`; `false` or absent leaves remote policy to explicit description evidence or unknown. |
| `description` | HTML passed to the normalizer to extract skills, experience and languages, hash content and retain at most a permitted 1 KB excerpt. |
| `published_on` | Date parsed as `00:00:00 UTC`. Provider update time remains unknown. |

Use the registered company. Salary and compensation fields are not returned and remain unknown.

## Limits and politeness

Numeric limits and pagination are not documented in the [Workable widget API reference](https://workable.readme.io/reference/jobs-1). Observed on 2027-01-01 (not documented):

- Unknown subdomains answer `404` with a non-JSON body.
- Responses return no `ETag` or `Last-Modified` header, so unchanged snapshots are detected by SHA-256 body hash.

Apply the [shared fetch contract](README.md#provider-adapter-contracts). Use HTTPS, validate every dial, allow at most three same-host redirects and charge every attempt. The local bucket allows two requests/s per host with burst four across boards. Use at most eight concurrent requests globally, 10 s per request, 8 MB per body and two retries with full jitter. Respect `Retry-After` across the host. Open the source breaker after five consecutive failures.

## Open assumptions

- Unverified assumption — `employment_type` values other than `Full-time` and any field outside the observed shape are unverified.
- Unverified assumption — pagination, complete single-response coverage for large boards, reuse rights, effective rate limits and `ETag`/`Last-Modified` support across all boards are unverified.
- Unverified assumption — cost, data quality, reliability and discovery latency require measurement or confirmation.
