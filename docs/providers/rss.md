# RSS and Atom

## Access

One `GET` per synchronization of one registered feed. The format is detected from the root element: `rss` with items under `channel` ([RSS 2.0](https://www.rssboard.org/rss-specification)) or `feed` with `entry` children ([Atom 1.0, RFC 4287](https://www.rfc-editor.org/rfc/rfc4287)). Any other root, XML that does not parse, a document type declaration or an undefined entity is `malformed`. No feed URL is constructed from a board token, and no endpoint is assumed for any specific site. Authentication requirements, reuse rights and rate limits are not established for feeds in general; verify each feed before activation.

## Registry rule

Only feeds the operator registered are fetched. `New(client, feeds)` takes the authorized registry: lower-case board token to absolute feed URL. The registry is copied at construction, so later changes to the caller's map have no effect.

| Check in `New` | Result |
|---|---|
| URL does not parse | rejected |
| Scheme other than `https` or `http` | rejected |
| URL carries user info | rejected |
| Empty host | rejected |
| Token outside `^[A-Za-z0-9_-]{1,64}$`, or two keys equal after lower-casing | rejected |
| Nil client | rejected |

| Rule in `Fetch` | Behaviour |
|---|---|
| Token absent from the registry | `not_found`, zero requests, old cache returned |
| Request target | exactly the registered URL, query included; `Host` and `BoardURL` on the source record never change it |
| Links inside the feed | kept as data when they are absolute `https` or `http`, never followed |
| Source identity | provider `rss`, token pattern and `SourceID = lowercase("rss:" + token)` checked before any request; a mismatch is `forbidden` |

## Fields used

| [RSS 2.0](https://www.rssboard.org/rss-specification) | [Atom 1.0](https://www.rfc-editor.org/rfc/rfc4287) | Use |
|---|---|---|
| `channel/item/guid` | `entry/id` | Posting identity |
| `channel/item/link` | `entry/link[@rel="alternate"]` or `entry/link` without `rel` | Canonical listing URL |
| `channel/item/title` | `entry/title` | Title text |
| `channel/item/description`, `content:encoded` | `entry/content`, `entry/summary` | Description text for the normalizer |
| `channel/item/pubDate` | `entry/published`, else `entry/updated` | Publication time |

Every other element and attribute is ignored. The `content:encoded` element is matched by its local name `encoded`, so the declared prefix and namespace URI do not change the result.

## Mapping to the canonical job

| Evidence | Canonical value |
|---|---|
| RSS `guid`, else `link`; Atom `id` | Required external ID as text, trimmed, scoped by source for the [job ID](../architecture/domain-and-data.md#domain-model). An item with neither is skipped, never invented. |
| `title` | Title text. Blank or absent stays unknown. |
| RSS `link`; Atom the first `link` with `rel="alternate"` or no `rel` | Canonical URL only when the trimmed value parses as an absolute `https` or `http` URL with a host. Anything else leaves the URL unknown. |
| RSS `content:encoded` when present, else `description`; Atom `content` when present, else `summary` | Description passed through as text. Character data of the element and its descendants is concatenated; markup is not interpreted here. The normalizer extracts fields and keeps at most a permitted 1 KB excerpt. |
| RSS `pubDate` | Parse strictly in this order: `time.RFC1123Z`, `time.RFC1123`, `time.RFC822Z`, `time.RFC822`. First success wins, converted to UTC. |
| Atom `published`, else `updated` when `published` is absent | Parse with `time.RFC3339`, converted to UTC. |
| Unparsable or absent date | Unknown. Never the current time, never first observation. |
| Repeated external ID inside one feed | The first item wins; later copies are dropped. |

## What stays unknown

A feed has no standard field for these values. They stay unknown and are never guessed from the title or the description.

| Value | State |
|---|---|
| Location, country, remote eligibility | Unknown |
| Company | Taken from registration, not from the feed |
| Salary, currency, period | Unknown |
| Seniority, employment type, category, skills, experience, languages | Unknown here; the normalizer extracts what the text supports |
| Application URL | Unknown; the listing URL is the only URL mapped |
| Provider update time | Unknown. Atom `updated` is used only as the publication fallback described above |
| Visibility (`isListed` equivalent) | Unknown |

## Limits and politeness

Apply the [shared fetch contract](README.md#provider-adapter-contracts). Use the shared client, validate every dial, allow at most three same-host redirects and charge every attempt. The local bucket allows two requests/s per host with burst four. Use at most eight concurrent requests globally, 10 s per request, 8 MB per body and two retries with full jitter. Respect `Retry-After` across the host. Open the source breaker after five consecutive failures.

| Bound | Formula |
|---|---|
| Requests per fetch | one GET, so `attempts ≤ 1 + 2 = 3` before separately counted redirects |
| Downloaded bytes per fetch | `3 × 8 MB = 24 MB` upper bound, including the bodies of failed attempts |
| Items read per feed | `items ≤ 500`; item 501 is not decoded |
| Requests per host | `2 requests/s`, burst `4` |

| Condition | Classification and effect |
|---|---|
| More than 500 items | `too_large`, the same signal the Lever adapter uses for its page cap. The snapshot is aborted, no postings are returned and the old cache is kept, so an incomplete feed cannot expire missing jobs. |
| Unregistered token | `not_found`, zero requests |
| 404, 410 | `not_found` |
| 401, 403, destination policy | `forbidden` |
| 429 | `rate_limited`, `Retry-After` kept as a host cooldown |
| 5xx, timeout, transport failure | `transient`, retried inside the remaining budget |
| Body above 8 MB | `too_large` |
| Unparsable XML, unknown root, DOCTYPE, undefined entity, `rss` without `channel` | `malformed`, baseline preserved |
| 304 with supplied validators | `notModified = true`, unchanged cache, no postings |
| Equal SHA-256 body hash without validators | `notModified = true`, unchanged cache, no postings |

Validators are sent only when the cache holds them. Without validators the body hash is stored and compared. The new cache holds one page keyed by the registered URL and the snapshot hash of the body. An empty feed is a complete empty snapshot, not a failure.

Items skipped for missing identity are not counted in `FetchStats`: the port exposes only `Requests`, `BytesIn` and `BytesOut`. This is recorded in `.fleet-note.txt`.

## Runtime wiring

The registry is configuration, not discovery. `providers.feeds` maps a board token to an absolute
feed URL. Validation at load rejects a token outside `^[A-Za-z0-9_-]{1,64}$`, a scheme other than
`https` (or `http` when `providers.allow_private_networks` is true), user info in the URL, an empty
host, a duplicate token after lower-casing, and more than 50 feeds. A query string is kept as part
of the registered URL.

| Condition | Runtime behaviour |
|---|---|
| `providers.feeds` empty | The `rss` provider is not registered |
| `providers.feeds` non-empty | The `rss` provider is registered and every feed host is added to the fetch client's allowed hosts |
| A seed with provider `rss` whose token is not in the registry | Startup fails |

The local mock serves `GET /feeds/{token}.xml` as an RSS 2.0 feed built from the same in-memory
jobs as the other mock providers, with an `ETag` and `If-None-Match` support, so a development
configuration can point the registry at the mock. Adding or removing a job through the mock control
endpoints changes the feed.

## Open assumptions

- Unverified assumption — the two format specifications cited above are not listed in `.fleet-ctx/facts.md`; the URLs were supplied by the task. The element names and date layouts are taken from those specifications, not from a verified fact sheet entry.
- Unverified assumption — per-feed rate limits, ETag and Last-Modified support, reuse and storage rights, completeness of the item list, discovery latency, reliability, data quality, cost and coverage. Verify per feed before activation.
- Unverified assumption — `guid` stability and `isPermaLink` semantics. The adapter uses the `guid` text as the external ID and does not interpret `isPermaLink`.
- Unverified assumption — whether a feed lists every open role. A feed that omits roles cannot be distinguished from a closed position, so expiry decisions need a verified complete list.
- Unverified assumption — using Atom `updated` as a publication fallback is a local rule. It is not evidence of a publication time.
- Unverified assumption — feeds may declare the content module with a different prefix or namespace URI. Matching the local name `encoded` is a local tolerance rule.
- Unverified assumption — the 500-item cap is a local bound set by this task, not a documented property of any feed.
