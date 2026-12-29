# Domain and data

## Domain model

The domain uses standard-library values. Application ports own use cases and infrastructure implements them. The independent governor package owns its store port. A registered board is fetched once. Jobs, companies and sources are global. Every profile, preference, match, application, feedback and delivery belongs to an authorized user. A deployment has one candidate or several [configured users](multi-user.md).

`T?` means unknown or not yet observed, represented by a nil Go pointer, JSON null or an absent attribute and SQL NULL. Required values have no suffix. Empty lists, false and zero are known values. `ID` and `enum` are strings, `time` is a UTC instant, `duration` an integer interval, `decimal` exact decimal text, `hash` a digest string, `number` a finite real and `int` a signed 64-bit integer. `[T]` is an ordered list and `map[K]T` a keyed collection. Each mutable stored item has `version int` for conditional updates. TTL items also have `expiresAt time?` for deletion eligibility.

| Entity | Fields and types | Meaning |
|---|---|---|
| Company | `companyID ID, name string, countries [string]?, restrictions [string]?` | Registered employer. Names alone cannot join employers. |
| JobSource (Source) | `sourceID ID, companyID ID, companyName string, provider enum, token string, host string, boardURL string, geographicCoverage [string]?, enabled bool, priority enum, state enum, accessRestrictions [string]?` | Derive URL from approved provider configuration. Validate access before enabling. [Source discovery](source-discovery.md) is optional and off by default. |
| JobSource scheduling | `lastSuccessfulAt time?, lastAttemptedAt time?, nextScheduledAt time?, pollingInterval duration, failureCount int, relevantJobRate number?, publicationFrequency number?, reliability number?, rankedAt time?, cooldownUntil time?, baselineComplete bool, syncPending bool, cache CacheState` | Unknown rates have no samples. Disabled sources need no next run. States are `active`, `backoff`, `open`, `half_open` and `disabled`, plus `pending`, `validated` and `rejected` for a source candidate that is not collected yet. |
| CacheState | `pages map[string]PageCache, snapshotHash hash?` with `PageCache{etag string?, lastModified string?, bodyHash hash?}` | Exact request identity selects HTTP validators. Advance only after a complete sync. |
| Source membership | `sourceID ID, externalID string, jobID ID, contentHash hash, state enum, aliasOf ID?, endedAt time?, pendingMatch bool, silent bool` | Track active or expired evidence, canonical owner and unfinished matching. Preserve baseline silence across retries. |
| Posting | `relocationSupport bool?` | Use explicit provider evidence before extracting relocation or visa sponsorship from the text. |
| Job identity | `jobID ID, externalID string, sourceID ID, companyID ID, companyName string, originalApplicationURL string?, canonicalURL string?, title string?` | The original preserves the chosen destination. Compare using a separate normalized copy. |
| Job requirements | `excerpt string?, requiredSkills [string]?, preferredSkills [string]?, experienceMinYears number?, experienceMaxYears number?, seniority enum?, employmentType enum?, category string?, languages [string]?` | Extract only explicit requirements. No full descriptions. |
| Job location and pay | `location [string]?, country string?, remotePolicy enum?, relocationSupport bool?, remoteEligibilityRestrictions [string]?, salaryMin decimal?, salaryMax decimal?, currency string?, salaryPeriod enum?` | Each pay component is independently nullable. No inferred currency, annualization or eligibility. |
| Job lifecycle | `publishedAt time?, providerUpdatedAt time?, firstObservedAt time, lastObservedAt time, lastUpdatedAt time, contentHash hash, status enum, expiredAt time?, repostOf ID?, possible_duplicate_of ID?` | Status is active or expired. Expiry is a local observation. An alias retains its provider identity. |
| Known job (dedup.Known) | `firstObservedAt time, jobID ID` | Within a layer, choose the earliest observation, then the smallest job ID. |
| Dedup key | `kind enum, hash hash, jobID ID` | `U` for canonical URL, `K` for company, normalized title and location. Skip incomplete keys. |

Accept only tokens matching `^[A-Za-z0-9_-]{1,64}$`. Compute `sourceID = lowercase(provider + ":" + token)` and `jobID = hex(SHA-256(sourceID + NUL + externalID)[0:16])`, giving `16 × 2 = 32` hex characters. Verify original identity on collision. See the [provider evidence rules](../providers/README.md).

| Clock | Authoritative evidence |
|---|---|
| `publishedAt` | Verified provider publication only. |
| `providerUpdatedAt` | Explicit provider revision time only. |
| `firstObservedAt` | First persisted observation of this identity, immutable across edits. |
| `lastObservedAt` | While active, derive from the source's last successful sync. Freeze the previous success when complete absence is observed. For a merged view take the latest confirmed member observation. |
| `lastUpdatedAt` | Local time of the last material job change, independent of sync attempts. |
| `notifiedAt` | Confirmed terminal delivery outcome for that user and notification only: delivered, or permanently failed. Enqueue time and attempts cannot supply it. |

| Entity | Fields and types | Meaning |
|---|---|---|
| User | `userID ID, telegramUserID ID, chatID ID?, enabled bool` | Resolve from the allowlist. Reject other identities. |
| CandidateProfile | `userID ID, categories [string]?, titles [string]?, skills [string]?, skillAliases map[string][string], experienceYears number?, seniority enum?, acceptedSeniorityLevels [enum], languages [string]?, countries [string]?, remoteEligibility [string]?` | Evidence about the candidate. Missing information remains unknown. |
| UserPreferences | `userID ID, companyIDs [ID], excludedCompanyIDs [ID], excludedTitleKeywords [string], acceptsRelocation bool, employmentTypes [enum]?, locations [string]?, remotePolicies [enum]?, hardDimensions [enum], weights map[enum]number, threshold number, alertsEnabled bool` | Materialize configured defaults. |
| JobMatch | `userID ID, jobID ID, matchedAt time, jobHash hash, profileVersion int, preferencesVersion int, verdicts map[enum]Verdict, score number, rejected bool, explanation string, matchedSkills [string], missingSkills [string], intentID ID?, notification Notification?` | `Verdict{result enum, score number, evidence string?}` uses compatible, incompatible or unknown. Key by stable first match time for each job. |
| UserFeedback | `userID ID, jobID ID, preference enum, changedAt time, actionID ID` | More like this or Less like this, independent of application status. |
| Application | `userID ID, jobID ID, state enum, changedAt time, history [Transition]` | `Transition{from enum?, to enum, at time, actor ID, actionID ID}`. First transition has no predecessor. |
| Notification | `id ID, userID ID, jobID ID, chatID ID, createdAt time, notifiedAt time?, status enum, expiresAt time` | Embedded delivery record in the match. Pending, delivered, uncertain, failed or expired. A permanent failure deletes the outbox item and keeps the intent so the job is never enqueued again. Preserve a minimal deduplication marker after payload removal. |
| NotificationOutbox | `id ID, userID ID, jobID ID, matchKey string, dueAt time, attempts int, dispatchState enum, payload string, expiresAt time` | Use a deterministic intent ID for the user and canonical vacancy. Retry the same intent. |
| IntegrationEvent | `id ID, type enum, schema_version int, occurred_at time, correlation_id ID, user_id ID?, idempotency_key string, payload JSON` | User ID absent for system events. Sortable IDs and a separate consumer cursor support replay. |

Create Discovered once for the candidate's tracked job. Authorized Telegram actions and authenticated application use cases, including optional n8n commands, append the previous and new state with the actual transition time. Supported states are Discovered, Saved, Ignored, Applied, Interview, Offer, Rejected and Withdrawn. Save, Ignore and Applied change state. Apply only opens the validated URL. Never submit an application or contact an employer. Reject stale predecessors and replayed actions without appending history.

| Entity | Fields and types | Meaning |
|---|---|---|
| SchedulerLease | `name string, owner ID?, fence int, acquiredAt time, validUntil time` | Increment the fence on acquisition. Only the current owner and fence can publish work or release. Clear ownership on release and preserve the fence. |
| SystemState | `paused bool, manualPause bool, reason string?, actor ID?, changedAt time?, mode enum, marginSince time?, noticeVersion int?, eventCount int, hostCooldowns map[string]time` | Require reason, actor and time for a pause. Persist recovery timing and emergency notice claim across ticks. |
| Cursor and Telegram offset | `consumer ID, after ID?` and `nextUpdateID int?` | Each consumer acknowledges a contiguous prefix. No offset before processing. |
| ResourceQuota | `name string, unit string, period enum, class enum, limit int, cutoff int, emergencyCutoff int, claimed int, used int, providerActual int?, providerForecast int?, sampledAt time?` | A month or day item holds all applicable counters by name. Classes and safety formulas are in [the governor design](algorithms.md#resource-governor-algorithm). |
| ResourceReservation | `reservationID ID, periodKeys [string], reserved Cost, actual Cost?, state enum, emergency bool, createdAt time, validUntil time, startedAt time?, settledAt time?` | `Cost = map[string]int` in declared units. Open holds have no deletion TTL. |
| ResourceUsageLedger | `month string, day string, totals Cost, timeBuckets map[time]Cost, updatedAt time` | Daily actual totals with time buckets for trailing usage. Use settlement instants for the trailing 24 h, then compact older detail into daily totals. |

## Database schema and access patterns

Use one configured DynamoDB table (deployment name `jobradar`) with string partition key `PK` and sort key `SK`. No secondary indexes, streams, replicas, point-in-time recovery or autoscaling. Encode composite components unambiguously. Use fixed-width sortable UTC time and a fixed-width complement for `invertedTime = maximum encoded time − encoded matchedAt`. A job ID breaks ties.

| Entity | PK | SK |
|---|---|---|
| Source | `SRC` | `<sourceID>` |
| Source membership | `SRC#<sourceID>` | `J#<externalID>` |
| Job | `JOB#<jobID>` | `META` |
| Job membership pointer | `JOB#<jobID>` | `M#<sourceID>#<externalID>` |
| Dedup key | `DEDUP#<kind>#<hash>` | `<jobID>` |
| Company | `CO#<companyID>` | `META` |
| User, profile, preferences | `USER#<userID>` | `META`, `PROFILE`, `PREFS` |
| Job match and embedded notification | `USER#<userID>` | `MATCH#<invertedTime>#<jobID>` |
| Application, feedback | `USER#<userID>` | `APP#<jobID>`, `FB#<jobID>` |
| Notification outbox | `OUTBOX` | `<time>#<id>` |
| Integration event | `EVT` | `<sortable id>` |
| Unique Telegram identity | `TG` | `<telegramUserID>` |
| Unique match per job | `USER#<userID>` | `JOB#<jobID>` |
| Notification intent digest | `INTENT` | `<id>` |
| Event idempotency key | `EVTKEY` | `<idempotencyKey>` |
| System state, lease, cursors and offset | `SYS` | `STATE`, `LEASE#tick`, `CURSOR#<consumer>`, `TG#OFFSET` |
| Governor state and recovery cursor | `SYS` | `GOVERNOR`, `RSV#CURSOR` |
| Quota counters | `QUOTA` | `M#<yyyy-mm>`, `D#<yyyy-mm-dd>` |
| Reservation | `RSV` | `<reservationID>` |
| Usage ledger | `LEDGER#<yyyy-mm>` | `<day>` |

Provision 10 RCU and 15 WCU. The [regional provisioned allowance](https://aws.amazon.com/dynamodb/pricing/provisioned/) leaves `25 − 10 = 15 RCU` and `25 − 15 = 10 WCU` for other tables before their consumption. [Provisioned billing](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/capacity-mode.html) uses configured capacity per hour. Secondary-index storage and capacity in this design are zero.

**Unit estimates.** Unverified assumption — model reads per page of `b` evaluated bytes as `R(b) = max(1, ceil(b / 4096))` for strong reads and `E(b) = R(b) / 2` for eventual reads. Sum pages, including filtered items. Model an ordinary item write as `W(b) = max(1, ceil(b / 1024))` using the larger old or new size. In the table `R`, `E` and `W` use the relevant item or page size. `T(n)` estimates `2 × n WCU` for a transaction changing `n` one-unit items. For larger rows use `2 × sum(W)`. Add strong reads for checked control records, conflict retries and each explicitly fetched item. A lease in the request context adds a lease read and a transactional condition check. Use T(1) instead of W for a single fenced write. A dash means zero. These are consumption estimates per operation, separate from provisioned rates.

| Caller and purpose | Operation | Key condition | Expected RCU | Expected WCU |
|---|---|---|---|---|
| Tick, admin, health | Get, conditional update on transition | `SYS / STATE` by version | R | W on change |
| Tick exclusion | Acquire if free or expired, release by fence | `SYS / LEASE#tick` | R each | T(1) each |
| Scheduler, source list, company list | Query pages, filter by due time or company in memory | `PK = SRC` in SK order | ΣR | — |
| Registration and source controls | Get, create if absent or update by version | `SRC / sourceID` | R | W |
| Changed sync start, completion, failure or daily tier change | Conditional update including cache and scheduling | `SRC / sourceID` | — | W, normally 1 |
| Changed board | Query membership, put changed or closed members with their job-partition pointer | `PK = SRC#sourceID`, prefix `J#`, plus `JOB#jobID / M#sourceID#externalID` | ΣR | T(2) per member write before dedup pointers |
| Closing job | Query every member of one canonical job, owner and aliases, in any state | `PK = JOB#jobID`, prefix `M#` | ΣR | — |
| Normalizer and job display | Get by derived ID, put if absent or changed | `JOB#jobID / META` | R per job | W per delta |
| Deduplicator | Query exact buckets, insert or remove pointers | `PK = DEDUP#U#hash` or `DEDUP#K#hash`, SK job ID for mutation | ΣR per bucket plus R per target job | T(1) per standalone mutation |
| Company administration and registration | Get or conditional put | `CO#companyID / META` from source or preferences | R | W on change |
| Commands and matcher | Get or versioned update | `USER#userID` and exact `META`, `PROFILE` or `PREFS` | R per item | W for profile or preferences. T(1) for a user, T(2) on registration, T(3) to change Telegram identity |
| Matcher, latest, top and stats | Query ordered matches, get exact match by key or by job, put exact match | `USER#userID`, prefix `MATCH#`, full SK, or `JOB#jobID` pointer then full SK | ΣR for pages, R for exact, 2R by job | T(2) on creation, W on update |
| Saved, applied, feedback and transition actions | Query prefix or get and conditional update exact item | `USER#userID`, `APP#` or `FB#` plus job ID | ΣR or R | W per change |
| Notifier enqueue | Transactionally mark match and insert intent once | Exact match, absent `OUTBOX / dueAt#id` and `INTENT / id` | R per match and intent | T(3) |
| Notifier drain | Query due range, claim before send, delete and mark delivered or permanently failed, or move retry | `PK = OUTBOX`, SK through current time including ties, exact match from intent | ΣR plus R per checked item | T(1) per claim, T(2) per delivery or permanent failure, T(3) per move |
| Match recovery | Reuse changed-board query, clear pending flag after durable effects | `PK = SRC#sourceID`, prefix `J#`, update by external ID and version with its pointer | ΣR if reloaded | T(2) per cleared member |
| Integration producer and cap maintenance | Append once, increment count or evict oldest | `EVT / id`, `EVTKEY / idempotencyKey`, first SK in `EVT`, `SYS / STATE` | R plus oldest page if full | T(3) on append, T(5) with eviction |
| Integration consumer | Query after cursor, acknowledge monotonically | `PK = EVT`, `SK > after`, `SYS / CURSOR#consumer` | ΣR plus R | W per advance |
| Telegram poller | Read and advance after durable effects | `SYS / TG#OFFSET` by prior offset | R | W per advance |
| Governor evaluation, budget and reconciliation | Get day and month, update usage snapshot | `QUOTA / D#date`, `M#month` and `SYS / GOVERNOR` | R each | T(1) per state update |
| Governor admission | Conditional transaction on ID, pause version and p periods | `RSV / id` absent, exact `SYS / GOVERNOR` and `QUOTA` keys | R per checked item | T(2 + p) |
| Governor dispatch, recovery | Get or query pages, mark start once | `RSV / id` or `PK = RSV` filtered for open and due | R or ΣR plus cursor read | T(2) per start, T(1) per cursor change |
| Governor commit or settlement | Conditional transaction on open hold, periods and daily ledger | `RSV / id`, original `QUOTA` keys, `LEDGER#month / day` | R per checked item | T(3 + p) with usage, T(2 + p) on release |
| Governor forecast and usage reports | Get the two UTC days covering the trailing 24 hours | `LEDGER#month / day` for each date | R per day | — |

Derive the sortable event ID once from the original occurrence time and idempotency key. Retain both on retry. Read events consistently before advancing a cursor. No tick operation performs a table scan. Page `SRC` once for selection. Recheck authoritative state before dispatch. Query one membership partition per changed sync, following its pages. Compare content and fuzzy candidates within already loaded company evidence or bounded reads of that company's known source partitions. Never search all jobs. Carry the stable match key in actions and intents. The `USER#userID / JOB#jobID` pointer stores that key, so rematching reads the pointer then the exact match: two key reads, never a match listing. Bound ranking and statistics to the requested window, disclose partial results and return a cursor. For future users, prefilter by company, location and category before per-user matching and meter each user's work.

The job membership pointer carries the membership fields and the same TTL, is written in the same transaction as every membership write, and is the only access path from a canonical job to its members. Combine membership, its pointer, job and changed dedup pointers for one delta transaction. For one member, its pointer, one job and two new dedup pointers, estimate `T(1 + 1 + 1 + 2) = 10 WCU` before extra checks. Avoid charging the component rows twice. Page reservation recovery with a persisted `SYS` consumer cursor. Outstanding claims continue to block capacity until settled. Never treat a partial page sequence as proof of absence. Stop on exhausted read, write or time budget.

**Sizing.** Unverified assumption — at roughly 250 B per source, the study approximates eventual read units by `companies × 250 / 8000` for one board per company. The planning figures for 100, 500, 1,000 and 10,000 companies are about 3, 16, 31 and 312 RCU per tick. Use the rounded per-page formula for admission. Pace reads against 10 RCU/s. An unchanged sync updates one source for 1 WCU when it fits one unit. Target about 1 KB per job. Trim the permitted excerpt first to fit metadata and never exceed 1 KB of excerpt. Charge measured size even when required fields exceed the target. At 50 jobs per company and 1.3 KB per job including related data, `companies × 50 × 1.3 KB` gives roughly 6.5, 32, 65 and 650 MB. Add retained history and other records separately before comparing with the [25 GB regional allowance](https://aws.amazon.com/dynamodb/pricing/provisioned/).

The study's approximate governance baseline of 8 WCU per tick corresponds to `T(2) + T(2)` for one period and a reservation on reserve and commit alone. With two periods, governor state and a daily ledger, the adapter estimate is `T(2 + 2) + T(3 + 2) = 8 + 10 = 18 WCU` before dispatch and lease writes. Pace transactions against 15 WCU/s and measure the actual path.

**SQLite equivalent.** Use the same logical fields, UTC encodings, expiry checks and conditional versions. Primary keys below provide ordered unique indexes with binary comparison. Additional local indexes support bounded queries. Store embedded lists and maps as JSON, with query and condition fields in typed columns. Keep application history and notification state in their parent rows.

| Tables | Primary key in order | Additional index or access path |
|---|---|---|
| `sources` | `source_id` | `(company_id, source_id)`, read all sources in source order for scheduling |
| `source_memberships` | `source_id, external_id` | `(job_id, source_id)` for aliases and closing reads, ordered by `source_id, external_id` |
| `jobs` | `job_id` | `(company_id, content_hash, job_id)`, `(expires_at, job_id)` |
| `dedup_keys` | `kind, hash, job_id` | Primary prefix for both kinds |
| `companies` | `company_id` | Primary key |
| `users`, `candidate_profiles`, `user_preferences` | `user_id` each | Unique `users(telegram_user_id)` |
| `job_matches` | `user_id, inverted_time, job_id` | Unique `(user_id, job_id)` |
| `applications`, `user_feedback` | `user_id, job_id` each | `applications(user_id, state, job_id)` |
| `notification_outbox` | `due_at, id` | Unique `(id)` and `(expires_at, id)` for cleanup |
| `integration_events` | `id` | Unique `(idempotency_key)`, `(expires_at, id)` |
| `system_state`, `scheduler_leases`, `cursors`, `telegram_offsets` | `state_key`, `name`, `consumer`, `bot_key` respectively | Exact keys |
| `resource_quotas` | `period_key` | One row per period with all counters |
| `resource_reservations` | `reservation_id` | `(state, valid_until, reservation_id)`, `(expires_at, reservation_id)` |
| `resource_usage_ledger` | `month, day` | `(expires_at, month, day)` |

SQLite uses one write transaction for each equivalent conditional group. Roll back on any failed predicate or unexpected affected-row count. A [PostgreSQL adapter](../runbooks/local.md) also exists for self-hosted use. Keep optional n8n persistence separate and permit only authorized use cases.

## Retention

Check logical expiry on reads, independently of physical deletion. Use DynamoDB TTL for eligible items and bounded SQLite cleanup for the same deadlines. Filter expired rows even when cleanup is late. Keep open holds visible for settlement even after their work deadline.

| Record | Retention and cleanup rule |
|---|---|
| Expired jobs, closed memberships and dedup pointers | Delete after `expiredAt + 90 days`. Retain active aliases and live ownership. Remove stale pointers conditionally and ignore dangling targets. Keep application history independent of job deletion. |
| Synchronization records | Overwrite the latest attempt, successful sync, cache, failure count and rates on the source. Keep no response archive or per-tick sync rows. |
| Logs | Rotate after `loggedAt + 7 days`. Keep a summary per tick without descriptions or personal data. |
| Notifications and outbox | Delete queued work on delivery or at `createdAt + 30 days`. Remove embedded payload and delivery detail at the same age without expiring the parent match. |
| Integration events | Hide at `occurred_at + 7 days` or earlier when appending would exceed 10,000 live events. Evict oldest first. Reconcile the count with bounded partition reads after TTL removals. Report a cursor gap if history was lost. |
| Reservations | Set TTL to `settledAt + 7 days` only after commit, release or full settlement. Never recycle IDs. |
| Usage ledger | Delete after the recorded day plus 13 calendar months. Retain current counters and unsettled period references. |
| Processed Telegram updates | Discard payloads after durable effects and offset advancement. Keep the next offset and action IDs for replay protection. [Telegram polling](https://core.telegram.org/bots/api) confirms updates using a higher offset and retains updates for at most 24 h. |
| Configuration, applications, feedback and controls | No automatic TTL. Preserve authorized state, history, cursors and lease fencing across pauses. |

## Adapter equivalence

Replay the same ordered operations against both stores with a fixed clock. Compare visible values, errors, cursors after decoding and committed effects.

| Contract test | Required result in both stores |
|---|---|
| Concurrent create and conditional update | Exactly one absent-key insert succeeds. Of two replacements using the same version, only one advances it. The loser receives a conflict and rereads. |
| Lease transfer | After expiry a new owner gets a larger fence. The old owner cannot publish, extend or release the replacement lease. |
| Transaction rollback | A stale member, insufficient quota in one period or duplicate intent aborts the entire conditional group. No partial counters, dangling pointers or notification marks. |
| Replay | Identical reservation, transition, event or notification intent has one effect. Conflicting reuse of an ID fails. Replaying a commit cannot charge twice. |
| Order | Sources sort by ID, matches newest first then job ID, outbox by due time then ID, events by sortable ID and memberships by external ID. Compare encoded bytes identically. |
| Pagination | Bind the opaque cursor to partition, range, direction and last evaluated key. Resume exclusively, even after deletion. Reject cross-query tokens. On fixed data all page sizes yield identical concatenated results. |
| Filtered pages and mutation | Continue through empty filtered pages with a cursor. Inserts before a cursor wait for a fresh traversal. Never infer absence from an interrupted traversal. |
| Visibility | After a successful conditional write, a control or identity read sees it. Hide logically expired rows before deletion. Expired open holds still count. |
| Unknowns and isolation | Round-trip unknown, empty, zero and false distinctly. A second user's prefix cannot return or mutate the first user's state. |
| Unchanged sync and delivery | A complete unchanged board changes only source metadata. A delivery acknowledgement atomically removes the intent and stamps its match. An ambiguous external send remains uncertain. |

## Open assumptions

- Unverified assumption — verify read and write rounding, consistency and transaction multipliers, page overhead, conditional failure costs and TTL lag with adapter measurements. These unit estimates are planning inputs.
- Unverified assumption — validate the 250 B source, 1 KB job target, 1.3 KB storage estimate, 50 jobs per company, one board per company, governance baseline and peak partition load against real encodings and churn.
- Unverified assumption — secondary-index capacity may share the regional allowance. This design creates no DynamoDB secondary index.
- Unverified assumption — measure retention overhead, time-bucket precision, SQLite contention, cleanup cost and whether bounded company and match traversals fit the tick budget.
