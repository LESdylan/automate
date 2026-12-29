# Ashby

## Access

For a validated board name use `GET https://api.ashbyhq.com/posting-api/job-board/{JOB_BOARD_NAME}?includeCompensation=true` from the [Ashby public job posting API](https://developers.ashbyhq.com/docs/public-job-posting-api). Plan one list request per synchronization. Authentication requirements are not documented in the supplied evidence. Verify access before activation.

## Fields used

Evidence is either documented by the [public job posting API](https://developers.ashbyhq.com/docs/public-job-posting-api) or observed live on 2026-12-29, one public board. A live observation confirms that a field exists and carries the stated JSON type; it does not make the field documented.

| Field | Evidence | Use |
|---|---|---|
| `id` | Not documented; observed live on 2026-12-29, one public board | Preferred posting identity |
| `jobUrl` | Documented | Listing link and identity fallback |
| `applyUrl` | Documented | Application link |
| `isListed` | Documented | Visibility |
| `title` | Documented | Job title |
| `department` | Documented | Preferred department |
| `team` | Documented | Department fallback |
| `employmentType` | Documented | Employment type |
| `location` | Documented | Primary location |
| `secondaryLocations[].location` | Documented | Additional locations |
| `isRemote`, `workplaceType` | Documented | Work arrangement evidence |
| `descriptionPlain` | Documented | Description |
| `publishedAt` | Documented | Publication time |
| `compensation.summaryComponents[].compensationType` | `compensation` documented; the component structure observed live on 2026-12-29, one public board | Selects the `Salary` component |
| `compensation.summaryComponents[].minValue`, `.maxValue` | Observed live on 2026-12-29, one public board | Salary bounds, numeric or null |
| `compensation.summaryComponents[].currencyCode` | Observed live on 2026-12-29, one public board | Salary currency |
| `compensation.summaryComponents[].interval` | Observed live on 2026-12-29, one public board | Salary period |

`descriptionHtml`, `address`, `shouldDisplayCompensationOnJobPostings`, `compensation.compensationTiers`, `compensation.compensationTierSummary` and `compensation.scrapeableCompensationSalarySummary` are present in the live shape and are not read. Every field the adapter reads was checked against the live shape; the only mismatch was the compensation structure, which is a component list and not a flat salary object.

## Mapping to the canonical job

| Evidence | Canonical value |
|---|---|
| Optional undocumented `id`, otherwise the last path segment of `jobUrl` | Use a present usable ID, otherwise the job URL path segment as external ID. Fail the snapshot if neither is usable. Scope by source for the [job ID](../architecture/domain-and-data.md#domain-model). |
| `isListed` | Exclude explicitly unlisted jobs from alerts. Hold unknown visibility for review. |
| `jobUrl`, `applyUrl` | The application link stays the original application URL. The canonical URL is built from the listing when there is one, otherwise from the application link. |
| `title`, `employmentType` | Preserve role and type. |
| `department`, otherwise `team` | Department, which the normalizer stores as the job category. Neither means unknown. |
| `location` plus `secondaryLocations[].location` | Locations in that order. Blank entries are dropped. No location means unknown. |
| `isRemote`, `workplaceType` | Conflicting arrangements remain unknown. Infer no country eligibility from `isRemote` alone. |
| `descriptionPlain` | Extract explicit skills, experience and languages, hash content and retain at most a permitted 1 KB excerpt. |
| `publishedAt` | Parse publication only. Provider update remains unknown. Observations and delivery use independent local times. |
| One `summaryComponents` entry with `compensationType` `Salary`, a `currencyCode` and a numeric `minValue` or `maxValue` | Salary minimum, maximum and currency, emitted in the `jobs.Salary` shape so the normalizer stays provider-neutral. Interval `1 YEAR` means a yearly period; any other interval leaves the period unknown. |

`Bonus`, `Commission` and `EquityPercentage` components are ignored. No salary is ever read from free text, from `compensationTiers` or from a summary string. A board without a usable `Salary` component leaves pay unknown.

Use the registered company. Preserve distinct source identities if a newly present ID changes the external key. Apply URL deduplication before alerting. Language, country code, relocation support and remote eligibility restrictions are not returned as fields and stay unknown unless the description text states them.

## Limits and politeness

Numeric limits and pagination are not documented in the [API reference](https://developers.ashbyhq.com/docs/public-job-posting-api). Reject truncated responses without expiring absent memberships.

Apply the [shared fetch contract](README.md#provider-adapter-contracts). Use HTTPS, validate every dial, allow at most three same-host redirects and charge every attempt. The local bucket allows two requests/s per host with burst four across boards. Use at most eight concurrent requests globally, 10 s per request, 8 MB per body and two retries with full jitter. Respect Retry-After across the host. Open the source breaker after five consecutive failures. Use conditional requests only with supplied validators, otherwise compare body hashes.

## Open assumptions

- Unverified assumption — `id` presence and stability are undocumented. It was present on one live board on 2026-12-29. Verify `jobUrl` stability.
- Unverified assumption — the `summaryComponents` structure was observed on one board on one day. `minValue` and `maxValue` were null in every posting read, so the numeric type is taken from the field name and not from an observed value. Whether other boards use the same component names is unverified.
- Unverified assumption — `interval` was only ever `1 YEAR` or `NONE`. The mapping of any other interval is unverified and leaves the period unknown.
- Unverified assumption — `address.postalAddress.addressCountry` was observed but is not read: whether it holds a code or a country name is unverified, so country stays unknown.
- Unverified assumption — verify authentication, reuse rights, complete single-response coverage, effective rate limits, ETag and Last-Modified support.
- Unverified assumption — cost, data quality, reliability and discovery latency require measurement or confirmation.
