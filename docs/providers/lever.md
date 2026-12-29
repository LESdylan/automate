# Lever

## Access

The [Lever Postings API](https://github.com/lever/postings-api/blob/master/README.md) documents `https://api.lever.co/v0/postings/` and `https://api.eu.lever.co/v0/postings/`. Choose the configured site host and request `GET /v0/postings/{site}?mode=json&skip=X&limit=Y`. No key is required for GET. Use a validated site token and a configured positive page size.

## Fields used

Evidence is either documented by the [Postings API](https://github.com/lever/postings-api/blob/master/README.md) or observed live on 2026-12-29, one public board. A live observation confirms that a field exists and carries the stated JSON type; it does not make the field documented.

| Field | Evidence | Use |
|---|---|---|
| `id` | Documented | Posting identity |
| `hostedUrl` | Documented | Hosted listing link |
| `applyUrl` | Documented | Direct application link |
| `workplaceType` | Documented | Work arrangement |
| `text` | Observed live on 2026-12-29, one public board | Job title |
| `descriptionPlain` | Observed live on 2026-12-29, one public board | First description part |
| `lists[].text`, `lists[].content` | Observed live on 2026-12-29, one public board | Description sections; `content` is HTML |
| `additionalPlain` | Observed live on 2026-12-29, one public board | Last description part |
| `categories.allLocations` | Observed live on 2026-12-29, one public board | Preferred location list |
| `categories.location` | Observed live on 2026-12-29, one public board | Location fallback |
| `categories.commitment` | Observed live on 2026-12-29, one public board | Employment type text |
| `categories.department` | Observed live on 2026-12-29, one public board | Preferred department |
| `categories.team` | Observed live on 2026-12-29, one public board | Department fallback |
| `country` | Observed live on 2026-12-29, one public board | Two-letter country code |
| `salaryRange.min`, `salaryRange.max`, `salaryRange.currency`, `salaryRange.interval` | Observed live on 2026-12-29, one public board | Disclosed pay |
| `createdAt` | Observed live on 2026-12-29, one public board | Milliseconds since the epoch; publication time when present |
| `location`, `commitment`, `team`, `department`, `level`, `group` as query filters | Documented | Fetch the complete board without these filters. Filter names are not evidence of returned fields. |

`description`, `descriptionBody`, `descriptionBodyPlain`, `opening`, `openingPlain` and `additional` are present in the live shape and are not read. `descriptionPlain` is preferred over the HTML variants.

## Mapping to the canonical job

| Evidence | Canonical value |
|---|---|
| `id` | Required external ID as text, scoped by source for the [job ID](../architecture/domain-and-data.md#domain-model) |
| `text` | Title |
| `descriptionPlain`, then each `lists[]` entry as its `text` followed by its `content`, then `additionalPlain` | Description, parts joined with blank lines. Blank parts are dropped. No part means unknown. |
| `categories.allLocations` when present, otherwise `categories.location` | Locations. Neither means unknown. |
| `categories.commitment` | Employment type text, passed through without interpretation |
| `categories.department`, otherwise `categories.team` | Department, which the normalizer stores as the job category |
| `country` | Country code; it takes precedence over a country guessed from title and location text |
| `salaryRange` | Salary minimum, maximum and currency. Interval `per-year-salary` means a yearly period; any other interval leaves the period unknown. Emitted in the `jobs.Salary` shape so the normalizer stays provider-neutral. |
| `hostedUrl`, `applyUrl` | The application link stays the original application URL. The canonical URL is built from the hosted listing when there is one, otherwise from the application link. |
| `workplaceType` | `remote`, `hybrid` and `onsite` map to the same policy. `unspecified` is unknown, not a policy. Eligibility restrictions remain unknown without evidence. |
| `createdAt` | Publication time when present and numeric. Absent, null, fractional or non-numeric means unknown. Provider update time stays unknown. |

Take company and source from registration. Language, relocation support, remote eligibility restrictions and required qualifications are not returned as fields; they stay unknown unless the description text states them. Hash the available normalized evidence. Record observations locally and notification time only on delivery.

## Limits and politeness

[Lever's two application POSTs per second](https://github.com/lever/postings-api/blob/master/README.md) concern application submissions. This adapter performs only GET. The GET limit is not documented.

Start `skip = 0` and advance by returned count. Under the short-page assumption below, finish when `count < limit`. Reject repeated pages or lack of progress. The local cap is ten pages. Ten full pages without completion evidence leave the snapshot incomplete. With retries the bound before redirects is `10 × (1 + 2) = 30` attempts, subject to the smaller remaining tick budget.

Apply the [shared fetch contract](README.md#provider-adapter-contracts). Use HTTPS, validate every dial, allow at most three same-host redirects and charge every attempt. The local bucket allows two requests/s per host with burst four across boards. Use at most eight concurrent requests globally, 10 s per request, 8 MB per body and two retries with full jitter. Respect Retry-After across the host. Open the source breaker after five consecutive failures. Use conditional requests only with supplied validators, otherwise compare body hashes.

## Open assumptions

- Unverified assumption — verify short-page termination, paging stability, page size, site region, effective GET limits, ETag and Last-Modified support.
- Unverified assumption — `createdAt` is undocumented. Its meaning and publication semantics are unverified; it is read as a publication time only when present and numeric.
- Unverified assumption — every field marked observed live was seen on one board on one day. Presence, naming and types on other boards are unverified. In particular `salaryRange.interval` was only ever `per-year-salary`, so the mapping of any other interval is unverified and leaves the period unknown.
- Unverified assumption — `categories.commitment` is free text such as `Regular Full Time (Salary)`. It is stored as the employment type text without interpretation; whether it reliably denotes a contract type is unverified.
- Unverified assumption — verify reuse rights, cost, coverage, data quality, reliability and discovery latency per site.
