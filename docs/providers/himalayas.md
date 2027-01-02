# Himalayas

## Access

The [Himalayas API documentation](https://himalayas.app/api) (read 2027-01-01, probed 2027-01-02) exposes `GET https://himalayas.app/jobs/api/search` with no API key.

Query parameters:

- `q`: free-text title query from the primary user's `/keys` `titles`
- `country`: ISO alpha-2 code or common country name from `/keys` `countries`
- `seniority`: comma-separated union of `Entry-level`, `Mid-level`, `Senior`, `Manager`, `Director`, `Executive` mapped from `/keys` `levels`
- `sort`: `recent`
- `page`: 1-based page number (20 jobs per page; the adapter fetches page 1 only)

## Fields used

| Field | Evidence | Use |
|---|---|---|
| `guid` | Read 2027-01-01, probed 2027-01-02 | External ID (`<companySlug>/<jobSlug>`) and listing URL |
| `title` | Read 2027-01-01, probed 2027-01-02 | Job title |
| `companyName` | Read 2027-01-01, probed 2027-01-02 | Posting company name |
| `companySlug` | Read 2027-01-01, probed 2027-01-02 | Posting company slug (`co-<slug>`) |
| `employmentType` | Read 2027-01-01, probed 2027-01-02 | Employment type (`Full Time`, `Part Time`, `Contractor`, `Temporary`, `Intern`, ...) |
| `locationRestrictions` | Read 2027-01-01, probed 2027-01-02 | Country restriction names (empty means worldwide) |
| `description` | Read 2027-01-01, probed 2027-01-02 | HTML description |
| `pubDate` | Read 2027-01-01, probed 2027-01-02 | Publication timestamp (unix seconds) |
| `applicationLink` | Read 2027-01-01, probed 2027-01-02 | Direct application URL |

`excerpt`, `minSalary`, `maxSalary`, `salaryPeriod`, `currency`, `seniority`, `expiryDate`, `totalCount`, `offset`, `limit`, `updatedAt` and `comments` are present in the response shape and are not used for posting normalization.

## Mapping to the canonical job

| Evidence | Canonical value |
|---|---|
| `guid` | External ID `<companySlug>/<jobSlug>` and `ListingURL`. Jobs whose `guid` is not under `https://himalayas.app/companies/` are skipped. |
| `applicationLink` | `ApplyURL` preserved byte for byte. Jobs whose `applicationLink` is not HTTPS are skipped. |
| `companyName`, `companySlug` | Overrides the source's company name and sets `CompanyID` to `co-<lower(slug)>`. |
| `locationRestrictions` | Copied when it holds 1 to 10 names; replaced by the request's `country` parameter when it holds more than 10 (or `nil` when no `country` was sent); empty stays `nil`. |
| `employmentType` | Passed to the normalizer for employment-type classification. |
| `description` | HTML passed to the normalizer to extract skills, experience and languages, hash content and retain at most a permitted 1 KB excerpt. |
| `pubDate` | Unix seconds converted to UTC `PublishedAt`. |
| Remote | Always `true` (Himalayas lists remote jobs). |

Salary fields are not mapped to `Compensation` and remain unknown. Duplicate `guid` values across requests in the same fetch yield one posting, and postings are sorted by `ExternalID`.

## Limits, terms and ceilings

Source: [https://himalayas.app/api](https://himalayas.app/api) (read 2027-01-01, probed 2027-01-02).

- Responses return 20 jobs per page and are cached for 4 hours (`cache-control: s-maxage=14400`). `updatedAt` changes between cache generations, so `SnapshotHash` is computed as SHA-256 over the decoded postings rather than the raw body.
- Measured response size is up to about 120 KB per page.
- Rate limits, as the page states them: with a free API key, 60 requests per minute and 10,000 per day; "requests without a key have lower limits", with no number given. The adapter sends at most 8 requests per fetch and fetches about every 4 hours.
- Terms, as the page states them: use `applicationLink` unchanged for every Apply button; show a visible link to the job on Himalayas or to himalayas.app as the source; show the jobs only on sites and apps you operate and do not pass them on to other job boards or aggregators; remove jobs once they expire.

| Term | How it is met |
|---|---|
| Apply link unchanged | The Apply button carries `applicationLink` byte for byte (`TestRenderHimalayasSourceAndApplyURL` in `internal/application/notify`) |
| Visible source link | Every alert for such a job has a `Source: Himalayas` line linking the job's page on Himalayas |
| Own sites and apps only | Jobs are shown in the private Telegram chat of the bot's members. Reading a private chat as "an app you operate" is an unverified assumption |
| Not passed on to other job boards | An application draft sends the stored excerpt of one job, at most 1 KB, to the AI tool on the owner's computer. Reading that as not passing jobs on to a job board or aggregator is an unverified assumption |
| Remove expired jobs | A job that is no longer in the search result is closed at the next fetch and leaves `/top` and `/latest` |

Live check on 2027-01-02 through this adapter, with the titles `Software Engineer` and `Backend Developer`, the country `Spain` and the levels `intern` and `junior`: 2 requests, 19 postings, and an immediate second fetch reported "not modified".

On the deployed watcher the same day, the first sync with the owner's keys finished about 4 minutes after `/addcompany himalayas search`, raised the stored job count from 62 to 96, and scheduled the next fetch 3 hours 46 minutes later.

Adapter ceilings:

- First page only (`page` 1).
- At most 8 requests per fetch (extra `(title, country)` pairs are skipped).
- Driven by the configured primary user's `/keys` (`titles`, `countries`, `levels`) only.
- Remote jobs only.
- Fetched about every 4 hours (`sources.MinInterval`), whatever the source's priority tier. The schedule's jitter of 10% applies on top, so an interval can be up to 24 minutes shorter or longer; an early fetch is answered from the API's cache. A `/keys` change makes the source due at once.
- No API key.
- A job that is still open but no longer on the first page of its query is closed like a removed job. It is reopened without a second alert if it returns.
- The single-job endpoint (`/jobs/api/companies/:company/jobs/:slug`) is not called before a job is shown.
- After `/keys` changes the titles, countries or levels, the next fetch can find jobs the bot has not seen; those that fit are alerted like any new job.
- The API's `seniority` label is used to filter the search only. The matcher still reads the level from the title.
