# 0006 Sources are provider and token pairs, not arbitrary URLs

## Status

Accepted

Status update 2026-12-29: [RSS and Atom feeds](../providers/rss.md) are supported through an operator-configured feed registry, and [source discovery](../architecture/source-discovery.md) with approval exists; SmartRecruiters and Workday are not built.

## Context

Every documented provider exposes a fixed base URL with a single variable segment. Greenhouse: `https://boards-api.greenhouse.io/v1/boards/{board_token}`, with `GET /jobs` and `GET /jobs/{job_id}`, no auth for GET and `content=true` adding descriptions (https://docs.greenhouse.io/job-board.html). Lever: `https://api.lever.co/v0/postings/` and `https://api.eu.lever.co/v0/postings/`, with `GET /v0/postings/{site}?mode=json&skip=X&limit=Y` (https://github.com/lever/postings-api/blob/master/README.md). Ashby: `GET https://api.ashbyhq.com/posting-api/job-board/{JOB_BOARD_NAME}?includeCompensation=true` (https://developers.ashbyhq.com/docs/public-job-posting-api). Accepting an arbitrary URL would turn the fetcher into a general-purpose HTTP client pointed at attacker-chosen hosts, and scraping arbitrary career pages would eventually require bypassing authentication or CAPTCHAs, which is forbidden.

## Decision

A source is the pair `(provider, board token)`. The adapter builds the URL; no caller supplies one.

| Element | Rule |
|---|---|
| Token pattern | `^[A-Za-z0-9_-]{1,64}$` |
| Source ID | `<provider>:<token>`, lowercased |
| Job ID | First 16 bytes, hex encoded, of `SHA-256(sourceID NUL externalID)` |
| Providers in the MVP | Greenhouse, Lever, Ashby |
| Transport | One shared HTTP client, https only, per-provider host allowlist, dial-time rejection of private, loopback and link-local addresses, at most 3 same-host redirects, 10 s timeout, 8 MB body cap |
| Politeness | Per-host token bucket at 2 requests/s with burst 4, global concurrency 8, `Retry-After` honoured as a host cooldown |
| Resilience | At most 2 retries with exponential backoff and full jitter, circuit breaker per source opening after 5 consecutive failures |
| Caching | `If-None-Match` and `If-Modified-Since` when the server supplied validators, body-hash comparison as fallback |

Provider specifics:

| Provider | Fetch shape | Publication time | External identifier |
|---|---|---|---|
| Greenhouse | One list request with `content=true`; no pagination documented | Unknown from the list; `first_published` appears only on single-job retrieval; `updated_at` is provider update time | `id` |
| Lever | Paginate with `skip` and `limit`, page cap 10 | Unknown; no timestamp field is documented | `id` |
| Ashby | One request | `publishedAt` | `id` when present, otherwise derived from `jobUrl`; no `id` field is documented |

`Provider.Fetch(ctx, source, cacheState)` returns postings, a new cache state, a not-modified flag and statistics.

## Consequences

| Effect | Detail |
|---|---|
| Positive | The SSRF surface is removed at the type level: a hostile URL cannot be expressed as a source |
| Positive | Deterministic identifiers make every write idempotent, which is what makes crash recovery safe |
| Positive | One hostname per provider makes the per-host rate limit meaningful; all boards of one ATS share a host |
| Negative | Companies not on a supported ATS cannot be tracked in the MVP |
| Negative | Automatic source discovery is deferred; a new source is a human-approved registration |
| Negative | Publication time stays unknown for Lever and for Greenhouse list results, so discovery latency and publication delay are reported separately rather than conflated |

The per-host limit is what bounds polling, not the tier interval: with 3 ATS hosts at 2 requests/s and a 12 s usable budget, a tick can issue at most `12 x 2 x 3 = 72 requests`. A 1-5 minute high tier is therefore possible only for a small fast subset of sources.

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Arbitrary URLs with a generic extractor | Reopens SSRF, requires unbounded parsing of hostile markup, and eventually requires bypassing authentication or CAPTCHAs |
| An allowlist of full URLs supplied by the user | Still lets a caller choose the host and path; the token pattern is a strictly smaller and checkable input |
| A per-source URL override for edge cases | One override reopens the whole SSRF surface and invalidates the host allowlist |
| SmartRecruiters, RSS and Workday in the MVP | Deferred; SmartRecruiters documents API key or OAuth authentication, which adds a credential surface (https://developers.smartrecruiters.com/docs/posting-api) |
| Browser-based rendering of career pages | Requires a headless browser, far more memory than 256 MB, and defeats the rate-limit accounting |
