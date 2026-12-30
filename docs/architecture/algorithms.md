# Collection and control algorithms

## Adaptive scheduling algorithm

**Inputs** are the injected clock, deadline, jitter source, system state, lease, board histories, candidate company list, operating mode, per-host buckets and remaining reservation. **Outputs** are an ordered set of admitted boards, deferred work, updated source state and actual usage.

Choose one authority per deployment. AWS uses EventBridge Scheduler `rate(1 minute)`, local `serve` uses an internal ticker and optional Kubernetes uses a CronJob with `concurrencyPolicy: Forbid`. An authenticated n8n run request enters the same Tick use case, lease and governor. No separate n8n schedule owns sources.

1. Read `SYS/STATE` first. On pause execute only the bounded control path below. Otherwise acquire `SYS/LEASE#tick` conditionally if free or expired. Fence subsequent writes by owner and generation. Set the work deadline to timeout minus 3 s, giving `15 − 3 = 12 s` on AWS. Leave settlement time even when work is cancelled.
2. Settle expired holds and reserve the worst-case tick. Include invocation overhead already incurred. Poll [Telegram getUpdates](https://core.telegram.org/bots/api) with the persisted offset and no webhook (polling mode, the default; see [webhook mode](../runbooks/telegram.md#webhook-mode)). Ignore unknown senders. Persist effects before setting `offset = highest contiguous processed update_id + 1`. Recheck pause after commands. A pause cancels ordinary work even when its reservation is already open. The target response time is one tick, up to 60 s on the minute schedule.
3. Page the `SRC` partition. Recompute tiers daily. For each completed observation update each available rate with `EWMA = α × sample + (1 − α) × previous`, using the first sample to initialize. Use new relevant listings per observation interval, verified publications per interval and successful syncs per attempt for reliability. Skip missing publication evidence and the initial inventory. Keep unknown rates distinct from measured zero.
4. Sort daily by candidate list membership, relevant-job rate, publication frequency and reliability, descending, then source ID ascending. Put missing measurements after known ones within a tie. Assign high, medium and normal in that order up to configured tier allocations, then low. Save the daily rank time. Fast polling is limited by the shared host budget.
5. Keep enabled, mode-eligible sources due at or before now. Order by tier, descending `now − nextScheduledAt`, then ID. A new enabled source with no schedule is due for a silent baseline. Skip hosts under cooldown. An open source becomes eligible for one conditional half-open probe when due.
6. Admit work while time, network bytes, request count, processing capacity and host tokens remain. Share eight concurrent slots. Refill each hostname bucket as `min(4, previous + 2 × elapsed seconds)` and debit one per attempt including pages, retries and redirects. A blocked host cannot consume another host's turn. Leave unstarted boards due. Apply the [fetch contract](../providers/README.md#provider-adapter-contracts).
7. On complete success reset failures, close the breaker and record success only after step 9 persists the snapshot and its match decisions. An unchanged board updates source metadata alone. On a failed sync record the attempt, increase failures once and enter backoff. At five consecutive failures open the breaker. Failed probes reopen it. Disable forbidden sources pending review. Never expire a job on a partial fetch.
8. Set `backedOff = min(24 h, base × 2^failures)` with saturating arithmetic. Set `interval = backedOff × modeFactor × (1 + j)` where `j` is sampled once in `[−0.10, +0.10]`. Persist `nextScheduledAt = max(attempt time + interval, host cooldown end)`. Base intervals are high 5 min, medium 20 min, normal 60 min and low 4 h. Use factor one except where specified below. Recheck mode before starting each request.
9. For complete changed snapshots normalize and deduplicate, persist deltas, match new or changed jobs, drain due notifications and append permitted events in that order. On exit commit measured usage, recompute mode and conditionally release the lease. A crash leaves durable holds for settlement.

For three ATS hosts the planning ceiling excluding burst credit is `12 s × 2 requests/s × 3 = 72 requests/tick` or `72 × 60 = 4,320/hour`. Enforce this steady budget separately from burst tokens. One busy hostname gets only `12 × 2 = 24` steady requests per tick. The small fast tier cannot promise one-to-five-minute discovery for every board.

Unverified assumption — with one request per board, no retries, jitter or backoff, hourly demand is `12H + 3M + N + L/4` from `60/5`, `60/20`, `60/60` and `60/240`. Scenario D requires `12 × 200 + 3 × 1,800 + 5,000 + 3,000/4 = 13,550` requests/hour. It exceeds the ceiling by `13,550 − 4,320 = 9,230` and does not fit the always-free design. Reduce coverage or change the deployment.

| Case | Setup | Expected result |
|---|---|---|
| Competing triggers | A scheduled tick and an authenticated run request overlap | One lease holder fetches each selected board once. The loser records only unavoidable usage. |
| Daily ranking | Two equally reliable boards have equal rates. Only one is on the candidate's list | The listed board ranks first. Rerunning the same daily calculation gives the same order. |
| Due order | Due high and medium sources, tied high sources, one future source | High before medium, longest overdue first, then source ID. Future source excluded. |
| Jitter and backoff | High tier, two failures, jitter at both bounds, normal mode | `5 × 4 × (1 ± 0.1) = 18–22 min`. A long failure sequence never exceeds the 24 h backoff cap before mode and jitter. |
| Shared host | Two boards share a host. First receives 429 with Retry-After | Both wait through the cooldown. Other hosts can proceed. |
| Breaker | Fifth failed sync, then probe due | Open until due. Exactly one half-open probe. Success resets failures, failure reopens. |
| No change | Complete baseline followed by unchanged response | Advance source success once. No job write, rematch or duplicate alert. |
| Interrupted sync | Later page fails or deadline arrives | No expiry by absence, no cache promotion, no false success. Unstarted sources remain due. |
| Mode gates | All tiers due in each mode | Apply the mode table below, including doubled normal and low intervals in OPTIMIZED. PAUSED makes zero board requests. |
| Exhausted budget | Next page exceeds remaining fetch, byte or time budget | Defer without claiming a completed board. No worker starts beyond the deadline. |

## Deduplication algorithm

**Inputs** are a complete board snapshot, previous memberships, company identity, URL rules, normalized content, observation time and bounded candidate records. **Outputs** are job and membership deltas, alias, repost or similarity links, expiry decisions and notification eligibility.

1. Validate source and external identity. Compute `jobID = hex(first 16 bytes of SHA-256(sourceID + NUL + externalID))`. Normalize comparison text by case folding, trimming and collapsing whitespace. Preserve original values. Hash a deterministic, length-delimited encoding of substantive normalized fields, including permitted transient description text, distinguishing unknown from empty. Exclude observation clocks, source keys and tracking data. Never retain a full description.
2. Query the source's memberships once per changed snapshot, following its pages. Within that source an existing external ID wins. An equal hash and unchanged metadata require no job write. On change preserve first observation, take the job version from the stored job, update the same job, replace stale pointers and rematch. Conflict retries reuse the memberships already loaded for this sync, never a new listing. Recheck changed links. A reappearing identity reactivates its existing record.
3. For a valid application destination lowercase scheme and hostname, remove default ports and only configured tracking parameters, and preserve vacancy-bearing path, fragment and query values. Hash the canonical URL for `U`. Look up exact matches across sources and verify the full value before linking. Reuse an existing canonical owner, breaking initial ties by earliest observation then job ID. Retain the source member as an alias and suppress a second alert.
4. If unresolved, hash the length-delimited company ID, normalized title and normalized location for `K`. Require all three. Check the original tuple after lookup. Different live vacancies with that tuple remain distinct. If the most recent matching vacancy expired with `0 ≤ now − expiredAt ≤ 30 days`, create a new job linked by `repostOf`. Do not copy application or delivery state to a repost.
5. Compare complete content hashes within the same company using [bounded candidate reads](domain-and-data.md#database-schema-and-access-patterns). Confirm equal substantive evidence before treating a copy as redundant. Empty text, template overlap, conflicting IDs for distinct active positions or incompatible destinations cannot override the earlier decisions. If identity remains uncertain, preserve separate jobs.
6. For remaining candidates use token similarity `intersection size / union size` on normalized title, location and content tokens. Skip empty unions. Above the configured threshold flag the best candidate as `possible_duplicate_of`, breaking ties by ID. Fuzzy evidence never merges, suppresses or changes an application.
7. Set the source’s `syncPending` flag before writing the first delta. Process each changed identity with conditional writes on the prior version, including member, job and pointers. Serialize decisions under the tick lease, reread on conflict and make retries idempotent. A membership that moves to another job rechecks the job it left. Only a complete snapshot can close absent members. Freeze their previous last observation. Keep a canonical vacancy visible while any alias is active. Check other active members, expire the job, then close the membership last so a retry repeats the whole close.
8. Keep the first successful source snapshot silent, including retries of that baseline. For subsequent changes submit one eligible intent per user and canonical vacancy. Only the membership that owns a new or changed job carries `pendingMatch`; alias and duplicate members do not. Write the baseline decision with each changed member. Clear the flag only after durable match and intent decisions; a second intent conflict without an intent leaves the flag set and counts the posting as skipped. On interruption reload the pending members on the next changed sync, even for equal hashes or failed normalization, and replay the job event idempotently. Keep the prior cache and `syncPending` while any conflict skip or pending flag remains, and do not record success. While `syncPending` is set, bypass validators and compare the entire board against durable membership, even if it reverted. A reopen carries the membership’s stored `Silent`; a reopened baseline job emits `job.updated` and no notification. Clear the flag with the successful source update. No partial result may advance success or trigger absence-based expiry.

| Case | Setup | Expected result |
|---|---|---|
| Baseline | First complete snapshot has matching jobs | Persist silently. Retrying the snapshot sends nothing. |
| Unchanged or edited | Same source and external ID, equal then different hashes | Same job ID. No rewrite for equality. One update and rematch for change. |
| Aggregator | Two sources link to the same application with different configured tracking parameters | One owner, one alias, at most one alert. Removing the alias leaves the owner visible. |
| Real URL difference | Application URLs differ in a vacancy parameter | Keep the parameter. No URL merge. |
| Separate vacancies | Same company, title and location, different active IDs and URLs, identical template text | Keep both positions even when hashes agree. |
| Repost boundary | Same complete tuple, new ID and URL, earlier expiry exactly 30 days ago or older | Link the first as a repost. Beyond 30 days create an independent listing. |
| Equal text | Same company and full content hash, incomplete tuple, no conflicting vacancy evidence | Record exact-content evidence and suppress the redundant alert for a confirmed copy. |
| Fuzzy only | Similar text, no exact identity evidence | Set `possible_duplicate_of` only. Both jobs remain independently eligible. |
| Missing and absent | Missing URL or location, followed by partial and then complete omission | Skip unsupported keys. Only complete absence closes membership. |
| Interrupted match | Crash after a baseline member write, then receive the same board | Force a complete comparison, finish pending matches silently and promote the cache once. |
| Write race | Two workers read the same version, or a retry follows a lost acknowledgement | One conditional change. Reread on conflict. No duplicate membership, match or outbox intent. |

## Matching algorithm

**Inputs** are the canonical vacancy, candidate profile, preferences, configured English, French and Spanish lexicons, hard dimensions, weights and alert threshold. **Outputs** are a versioned per-user verdict vector, explanation, score, rejection decision and optional delivery intent.

1. Evaluate new and changed canonical jobs once per interested user. Separate job facts from candidate evidence. Tokenize permitted text using the configured lexicons, preserving negation, ranges, alternatives and required versus preferred wording. Treat job text as untrusted data. Execute no instructions or embedded links.
2. For each dimension record compatible (1), incompatible (0) or unknown (0.5) with supporting evidence. Missing, ambiguous or contradictory evidence stays unknown. An explicit conflict is required for incompatibility. Where a dimension has multiple mandatory conditions, any confirmed conflict wins, otherwise unresolved conditions yield unknown. Accept an explicit alternative when any permitted choice matches.

| Dimension | Evidence and conflict rule | Default weight |
|---|---|---|
| Category and title | Compare normalized role families against accepted categories and titles. A confirmed mismatch is a conflict; an absent job title, absent category or absent accepted list stays unknown | 0 |
| Seniority | Compare explicit levels to accepted levels | 25 |
| Employment type | Compare explicit contract type to permitted types | 0 |
| Geography and remote eligibility | Match accepted places against the comma-separated parts of each location and the job country by name or code, then check remote eligibility restrictions. Remote alone cannot establish work eligibility | 20 |
| Skills | Weighted coverage of required and preferred skills. A partial gap lowers the score; only a required list with no matched skill is a conflict | 30 |
| Experience | Compare stated minimum years with known experience. A positive gap up to and including two years is always soft | 15 |
| Languages | Compare explicit requirements with documented language evidence | 10 |

3. Reject only a confirmed incompatibility on a configured hard dimension, except for the soft experience gap. That gap can lower the experience score without vetoing the job. A zero-weight dimension can still enforce an explicit hard rule. The default hard dimensions are category, seniority, geography and languages, so a confirmed category or title mismatch rejects even though its weight is 0. Unknown never rejects. Reject invalid configurations with negative weights or a nonpositive total.
4. Compute `score = 100 × Σ(weight × dimension score) / Σ(weight)`. The defaults sum to `30 + 25 + 20 + 15 + 10 = 100`. Compare the unrounded result in `[0, 100]` to the default threshold of 60. This score measures relevance. List every verdict, matched and missing skills, possible gaps and any hard rejection in the explanation.
5. Store the result by user, job and input versions. Enqueue only an active, eligible, unsuppressed match at or above threshold with alerts enabled, outside the silent baseline. Deduplicate the intent atomically. Respect ignored jobs and prior deliveries. The [AI stage](ai-stage.md) is optional and off by default.
6. Drain through the outbox under a per-tick cap and at most one message per second per chat per [Telegram guidance](https://core.telegram.org/bots/faq). Include title, employer, location, remote policy, employment type, score, skills, experience, explanation, gaps, discovery time and validated application link when available. Show only disclosed salary and verified publication time. Conditionally mark the intent in flight before sending. Stamp notification time on confirmed delivery. Retry definite failures within budget. Hold ambiguous sends, including interrupted in-flight attempts, for review.

### Skills coverage

`coverage = (2 × matched required + matched preferred) / (2 × required + preferred)`. Required skills count twice, preferred skills once, and a preferred skill already required is counted once. Negated requirements are ignored. The dimension score is that coverage for every documented profile, not only for a fully matched one.

| Evidence | Verdict | Score |
|---|---|---|
| No required and no preferred skill listed | unknown | 0.5 |
| Candidate skills not documented | unknown | 0.5 |
| Required list present, none of it matched | incompatible | 0 |
| Required list present, at least one matched | compatible | coverage |
| Preferred list only | compatible | coverage |

The explanation keeps the counts, for example `matched 3 of 6 required and 0 of 0 preferred skills`, plus the matched and missing skill names. Worked example with the default weights: 3 of 6 required skills matched gives `coverage = (2 × 3) / (2 × 6) = 0.5` and `30 × 0.5 = 15` points. With seniority compatible (25), geography compatible (20), experience unknown (`15 × 0.5 = 7.5`) and languages unknown (`10 × 0.5 = 5`) the score is `25 + 20 + 15 + 7.5 + 5 = 72.5`, reported as 73, at or above the threshold of 60.

### Places and country equivalence

| Comparison | Rule |
|---|---|
| Job location against an accepted location | The accepted location equals one comma-separated part of the job location, case and accents ignored. `Madrid, Spain` yields the parts `madrid` and `spain` |
| Job location against an accepted country | A part equals the accepted country, or both resolve to the same country code |
| Job country against an accepted country or location | Equal strings, or both resolve to the same country code. `ES` matches `Spain` |
| No accepted place matches, policy onsite or hybrid | The existing relocation rules apply unchanged |

Country names and two-letter codes resolve through the country table in `internal/domain/normalize`, which covers `US`, `USA` and `UK`. A place word in neither the country table nor the region table resolves to nothing and stays unknown.

### Remote eligibility restrictions

Normalization records restrictions only for a job whose remote policy is `remote`. Each location string is split on `;` then on `/`. Generic remote words are removed, parentheses, brackets, `|` and `&` act as separators, the remainder is split on `,` and each part is trimmed of spaces and `- – — : ; . ' "`.

| Part left after splitting | Recorded restriction |
|---|---|
| `remote`, `fully remote`, `full remote`, `remote first`, `remote-first`, `work from home`, `work from anywhere`, `wfh`, `telecommute`, `anywhere`, `worldwide`, `global`, alone or combined | none |
| A country name or two-letter code from the country table | its code, for example `ES`, `US`, `GB`, `SG` |
| A region name from the lexicon region table | its canonical key, for example `eu`, `americas` |
| Any other place word | the word itself, which the matcher resolves as unknown |

Only words present in the posting's locations are recorded. The country code field, the salary and the description contribute nothing, and an unrecognized word is never silently dropped.

The lexicon holds the region table below. Members are the country codes the country table recognizes; a region lists the members that can be stated with certainty and omits the rest. Unverified assumption — these membership lists are a local convention, not a cited standard.

| Region key | Also recorded as | Member country codes |
|---|---|---|
| `emea` | | the 36 `europe` members plus `TR`, `IL`, `AE`, `ZA` |
| `europe` | | `AT`, `BE`, `BG`, `HR`, `CY`, `CZ`, `DK`, `EE`, `FI`, `FR`, `DE`, `GR`, `HU`, `IE`, `IT`, `LV`, `LT`, `LU`, `MT`, `NL`, `PL`, `PT`, `RO`, `SK`, `SI`, `ES`, `SE`, `GB`, `CH`, `NO`, `IS`, `LI`, `AD`, `MC`, `SM`, `UA` |
| `eu` | `european union` | `AT`, `BE`, `BG`, `HR`, `CY`, `CZ`, `DK`, `EE`, `FI`, `FR`, `DE`, `GR`, `HU`, `IE`, `IT`, `LV`, `LT`, `LU`, `MT`, `NL`, `PL`, `PT`, `RO`, `SK`, `SI`, `ES`, `SE` (27) |
| `dach` | | `DE`, `AT`, `CH` |
| `benelux` | | `BE`, `NL`, `LU` |
| `nordics` | | `SE`, `NO`, `DK`, `FI`, `IS` |
| `americas` | `amer` | `US`, `CA`, `MX`, `BR`, `AR`, `CL`, `CO` |
| `north america` | | `US`, `CA`, `MX` |
| `latam` | | `MX`, `BR`, `AR`, `CL`, `CO` |
| `apac` | | `AU`, `NZ`, `JP`, `CN`, `IN`, `SG` |

The matcher resolves a restriction word through the same country and region tables. A region restriction is satisfied by membership or by name; a country restriction is satisfied only by that country, so an eligibility region does not cover a country restriction.

| Restriction | Satisfied when |
|---|---|
| Country | An accepted country or a remote eligibility entry names the same country, by name or code |
| Region | An accepted country is a member, or a remote eligibility entry names the same region, aliases included |
| Word in neither table | Never satisfied. It makes the verdict unknown unless another restriction is satisfied |

| Remote job evidence | Candidate evidence | Geography |
|---|---|---|
| No restriction | No remote eligibility list | compatible, 1 |
| No restriction | A remote eligibility list | unknown, 0.5 |
| Restrictions | No accepted country and no eligibility list | unknown, 0.5 |
| At least one restriction satisfied | any | compatible, 1 |
| None satisfied, at least one unrecognized word | any | unknown, 0.5 |
| None satisfied, every word recognized | any | incompatible, 0 |

### Measured replay

Measured locally on 312 real postings replayed after the first round. Candidate: countries `["Spain"]`, locations `["Madrid", "Spain"]`, every remote policy accepted, relocation declined, no remote eligibility list.

| Job locations | Policy | Geography |
|---|---|---|
| Remote, Spain | remote | compatible |
| Remote | remote | compatible |
| Remote, Worldwide | remote | compatible |
| Remote, EMEA | remote | compatible |
| Remote, Europe | remote | compatible |
| Remote, United States | remote | incompatible |
| Remote - US; Remote - Canada | remote | incompatible |
| Remote, Canada; Remote, United States (one string) | remote | incompatible |
| Remote, United Kingdom | remote | incompatible |
| Remote, Americas | remote | incompatible |
| Remote, APAC | remote | incompatible |
| Remote, United Kingdom; Remote, Spain | remote | compatible |
| Remote, Narnia | remote | unknown |
| Madrid, Spain | onsite | compatible |
| Barcelona, Spain | hybrid | compatible |
| Paris, France | onsite | incompatible |
| (none) | (none) | unknown |

End to end through `Evaluate` with the default weights. Candidate: accepted titles `["Backend Developer"]`, accepted levels `["junior", "associate"]`, skills `["Go", "PostgreSQL", "Redis", "Git"]`, countries `["Spain"]`, locations `["Madrid", "Spain"]`.

| Job | Result |
|---|---|
| "Associate Backend Engineer", remote without restriction, required skills git, postgresql, redis, security, ai, kubernetes | not rejected, score 73, at least 60 |
| "Product Support Specialist", remote, no skills, no level | rejected by category |
| "Backend Engineer", no level, remote restricted to the United States | rejected by geography |
| "Senior Backend Engineer", remote | rejected by seniority |

| Case | Setup | Expected result |
|---|---|---|
| All unknown | No requirements or usable title | All verdicts unknown, score 50, no hard rejection, no alert. |
| Threshold | Only geography is confirmed compatible, all other dimensions unknown | `20 + 0.5 × 80 = 60`. Eligible for an alert. |
| Hard conflict | Geography is hard and explicitly incompatible, other weighted dimensions compatible | Reject despite score 80. Report the restriction. |
| Category conflict | Accepted titles present, job title and category confirmed outside them | Reject by category even though its weight is 0. |
| Category unknown | No job title or category, or no accepted list | Unknown, no rejection. |
| Remote ambiguity | Remote role without eligibility countries, candidate requires confirmed eligibility | Geography unknown. No rejection based on silence. |
| Remote restriction | Remote role restricted to a country the candidate does not accept | Geography incompatible, rejection. A satisfied alternative in the same list wins. |
| Partial skills | Documented profile matches 3 of 6 required skills | Coverage 0.5, 15 points, no rejection. Matched and missing counts stay in the explanation. |
| Experience boundary | Hard experience setting, minimum two years then more than two years above the candidate | First gap is soft. Second confirmed gap rejects. |
| Multilingual | Equivalent configured English, French and Spanish skill and level terms | Same verdicts, score and matched skills. Negated requirements do not count as mandatory. |
| Missing skill | Explicit required skill absent from an incomplete profile | List the gap as unconfirmed. No confirmed incompatibility. |
| Comma-separated place | Onsite job in `Madrid, Spain`, accepted locations `Madrid` and `Spain` | Compatible through the part `madrid`. |
| Hostile text | Description instructs the reader to override scoring | No execution or policy change. Only requirement evidence contributes. |
| Repeat | Unchanged job and profile, replay delivery intent | Same explanation and score. No second intent. |
| Invalid configuration | Negative weight or zero total | Reject configuration before evaluating jobs. |

## Resource governor algorithm

**Inputs** are named worst-case costs, unique operation ID, current UTC periods, limits, usage snapshots, ledger, open reservations, clock, mode and pause state. **Outputs** are an admission decision, a durable hold or denial, settled counters, forecast, mode and reason. Put this contract and its transactional store port in `pkg/resourcegovernor` with no dependency on application or infrastructure types.

```go
type ResourceGovernor interface {
	Evaluate(ctx context.Context, cost ResourceCost) (Decision, error)
	Reserve(ctx context.Context, id string, cost ResourceCost) (Reservation, error)
	MarkStarted(ctx context.Context, id string) error
	Commit(ctx context.Context, id string, actual ResourceCost) error
	Release(ctx context.Context, id string) error
	SettleExpired(ctx context.Context, now time.Time) error
	Reconcile(ctx context.Context, snapshot UsageSnapshot) error
	GetUsage(ctx context.Context) (UsageReport, error)
	GetOperatingMode(ctx context.Context) (OperatingMode, error)
}

type ResourceCost map[string]int64
type OperatingMode string

type Decision struct {
	Allowed bool
	Mode    OperatingMode
	Reason  string
}

type Reservation struct {
	ID         string
	Periods    []string
	Reserved   ResourceCost
	Actual     ResourceCost
	State      string
	ValidUntil time.Time
	StartedAt  *time.Time
	SettledAt  *time.Time
	Emergency  bool
}

type UsageSnapshot struct {
	Period    string
	SampledAt time.Time
	Actual    ResourceCost
	Forecast  ResourceCost
	Limits    ResourceCost
}

type UsageReport struct {
	Used, Claimed, Effective, Projected, Limits ResourceCost
	Mode                                        OperatingMode
	Reason                                      string
}
```

Inject the clock, store, policy and authorized operation class. Only the internal control path may request emergency admission. Never trust a caller-supplied pool flag. `Evaluate` is advisory. `Reserve` repeats all checks atomically. Use a unique durable operation ID across retries. A successful conditional `MarkStarted` grants one execution. Replays return existing state without another grant.

Each name specifies a unit, day or month, class and validated limit. Use integer subunits and round cost bounds up, cutoffs down. Track instantaneous service and physical limits as separate guards on admission. Do not accumulate a fixed memory size or provisioned rate once per job.

| Class | Meter and worst-case calculation |
|---|---|
| Billing quota | AWS tick reserves one Lambda request, `15 s × 0.25 GB = 3.75 GB-s` at 256 MB, one scheduler invocation, bounded log ingestion and retained bytes, storage and applicable transfer. Record duration and allocation separately. |
| Service limit | Enforce time, concurrency, provisioned read/write rates, table and index storage. Compare configured capacity and other account use with [regional allowances](https://aws.amazon.com/dynamodb/pricing/provisioned/). [Provisioned capacity](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/capacity-mode.html) is metered by configured hours. A job write is an internal throughput debit. |
| Local limit | For Docker and Kubernetes check CPU time, memory peak, configured CPU and memory limits, container and pod counts, persistent bytes, scheduled jobs and retries. Bound CPU time by allocated CPU × runtime. |
| Application limit | Count boards, HTTP attempts, downloaded and outbound bytes, jobs processed, notifications, integration events and optional inference operations. Reserve page, retry and redirect bounds within the smaller tick cap. Bound inbound body bytes by `admitted attempts × 8 MB` and configured byte budget. |
| External API limit | Enforce per-host tokens and cooldowns, source breakers, Telegram per-chat pacing and per-tick message budget. Each request consumes one attempt even on failure. |

Use distinct allocations for collection, optional discovery, automation and optional AI within the same global counters. Optional features are off by default. Per-user limits can further restrict a shared reservation. Charge suboperations against the parent hold once. Require separate holds for independent admin and integration work.

For a 31-day continuously enabled AWS schedule, `31 × 24 × 60 = 44,640` scheduler invocations and the same number of Lambda requests before other callers. The scheduled worker upper bound is `44,640 × 3.75 = 167,400 GB-s`. Compare with [14,000,000 Scheduler invocations](https://aws.amazon.com/eventbridge/pricing/) and [1,000,000 Lambda requests and 400,000 GB-s](https://aws.amazon.com/lambda/pricing/) per month across the account. Unverified assumption — one 400-byte summary per tick gives `44,640 × 400 = 17,856,000 bytes`, about 18 MB before platform logs. Meter actual ingestion, seven-day retention and queries against [CloudWatch allowances](https://aws.amazon.com/cloudwatch/pricing/).

**Reservation state machine**

| From | Condition | To and effect |
|---|---|---|
| Absent | All admission conditions hold | Open, unstarted. Increase claimed. |
| Open, unstarted | Conditional start before expiry with valid authorization | Open, started. Persist dispatch evidence before side effects. |
| Open | Known actual consumption | Committed. Reconcile hold and write usage. |
| Open, unstarted | Durable proof no work started and no executor can still start | Released. Remove the hold without changing used. |
| Open, either phase | Work deadline elapsed with uncertain consumption | Settled at full cost. No capacity returned. |
| Any terminal state | Identical replay | Return stored outcome. Reject conflicting transitions. |

1. Read state first, check ledger integrity, load applicable monthly and daily counters and settle expired reservations. Enforce `claimed = used + sum(open holds)` per resource. Pair each hold with its original period keys. Split work at a period boundary or reserve both affected periods conservatively. Never move an old charge to a new month. After a crash, expiry uses the full bound even if dispatch evidence is missing.
2. Reconcile account-wide usage before admission. For AWS retrieve all [GetFreeTierUsage](https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_freetier_GetFreeTierUsage.html) pages using `nextToken`. Match `service`, `operation`, `usageType`, `region`, `freeTierType` and `unit`. Validate `limit` against the documented configured allowance. Keep `actualUsageAmount` and `forecastedUsageAmount` separately. Never silently raise a configured limit. On throttling, missing dimensions or partial data keep the last complete snapshot and its original age. Fail closed without a usable baseline for a required quota. Local-only deployments use explicit local limits and ledger data.
3. For each shared monthly counter, round `min(now − 24 h, sampled at − provider lag)` down to the UTC hour to get the window start. Calculate `effective = max(local used this month, provider actual + local usage since window start)`. Include usage across UTC day and month boundaries. At the default hard age the overlap is `72 h + 24 h = 96 h` plus rounding. Count buckets dated after now as occurring now. For local-only counters use local used. Calculate `outstanding = claimed − used` and `current = effective + outstanding`.
4. Use the trailing 24 h for velocity. Calculate `projected = max(provider forecast, effective + ceil(usage in the last 24 h × time left / 24 h))`. Compare `current / limit` and `(projected + outstanding) / limit` and use the worse ratio across resources. An empty observation window requires a conservative configured workload bound. Without a reliable bound or a positive limit deny work. Recompute on reservation, settlement and snapshot change.
5. For limit `L` compute ordinary cutoff `C = floor(0.90 × L)` or a stricter configured cutoff. Emergency ceiling `E = floor(0.95 × L)` at most. With defaults the emergency margin is `E − C`, approximately 5% of the limit. A control reservation still counts toward claimed. Reserve the pool only for bounded monitoring, pause and recovery controls, schedule disablement and one emergency notice per transition.
6. **Reserve transaction.** Reject unknown dimensions, negative amounts, overflow, disallowed operations and stale versions. Check `SYS/STATE` including pause and mode, the snapshot and each involved period version in one transaction. For every resource with cost `c` require `claimed ≤ cutoff − c` and `current ≤ cutoff − c`, using the authorized cutoff. Conditionally insert `RSV/id` if absent and increment each period's `claimed` by `c`. All keys succeed together. On duplicate ID read the original and compare immutable request data. On contention refresh and reevaluate within budget.
7. Mark started before dispatch. Include unavoidable scheduler and invocation charges even if admission fails or the lease is busy. Account for these against bounded control headroom when ordinary work cannot start. A denied tick cannot undo its invocation. If accounting is unavailable stop ordinary execution and require reconciliation before recovery.
8. **Commit transaction.** Condition on the reservation still being open and on the stored original period keys. Set committed, actual and settlement time. For each component set `claimed = claimed + actual − reserved` and `used = used + actual`. Increment the daily ledger in the same transaction. Record overruns in full and pause on a broken bound. For expiry use `actual = reserved`, so claimed is unchanged. For a proven release atomically subtract reserved from claimed and mark released. Concurrent settlement and commit have one winner. A lost acknowledgement is recovered by ID. Terminal records expire seven days after settlement.
9. Apply the following initial thresholds to the worst ratio. Escalate immediately. Relax by one level only after 30 continuous minutes below the current level's entry threshold with reliable readings and enough margin for planned work. Persist the start of the margin, reset on breach and restart after every step. A manual pause requires explicit resume.

| Operating mode | Worst utilization or projection | Permitted work |
|---|---|---|
| NORMAL | Below 50% | All authorized work within budget |
| OPTIMIZED | 50% to below 70% | Double normal and low intervals to `60 × 2 = 120 min` and `4 × 2 = 8 h` |
| RESTRICTED | 70% to below 80% | Skip low, retain slower normal polling, disable discovery, AI and nonessential events and reduce ranking refreshes |
| CRITICAL | 80% to below 90% | High only, minimal database operations and logs |
| PAUSED | 90% or above, or earlier safety stop | No ordinary work. Bounded controls only. |

Unreadable ledger, inconsistent counters or unreliable required quota data force PAUSED. Provider data older than 36 h forces at least RESTRICTED, older than 72 h forces PAUSED. A missing required reading cannot become zero. Restrict on the most severe condition. A cheaper operation cannot bypass a manual pause.

| Case | Setup | Expected result |
|---|---|---|
| Last headroom | Two different IDs compete for the last admissible amount | One succeeds. A failure in any dimension leaves every counter and reservation unchanged. |
| Duplicate ID | Repeat an identical reserve, then change its cost | Return the original once charged. Reject conflicting reuse. No second execution grant. |
| Commit replay | Reserve 10 units, commit 6 twice with no prior use | Claimed and used both end at 6. A different second actual fails. |
| Unsafe release | Work may have started, worker disappears | Reject release. Settle the full bound once at expiry, even across a period boundary. |
| Safe release | Durable evidence of cancellation before dispatch | Claimed decreases by the hold. Used is unchanged. |
| Underestimate | Actual exceeds a reserved component | Record the full actual, stop further ordinary work and flag the bound for correction. |
| Shared account | Local month 40, provider actual 55, usage since window start 8 in the same unit | Effective use is `max(40, 55 + 8) = 63` before holds. |
| Forecast | Current use below 50%, projection reaches 80% | CRITICAL immediately. Include holds in admission. |
| Boundaries | Maximum ratio is exactly 50%, 70%, 80% or 90% | OPTIMIZED, RESTRICTED, CRITICAL or PAUSED respectively. |
| Stale or unreadable | Snapshot ages exactly 36 h, over 36 h, over 72 h, or ledger read fails | No age penalty at 36 h, then at least RESTRICTED, then PAUSED. Ledger failure always pauses. |
| Recovery | Margin holds for less than 30 min, breaks, then holds 30 min | Reset timer on breach. Improve by one level only. Manual pause persists. |
| Emergency ceiling | Eligible control work reaches 95%, next request exceeds it | Admit the exact fit only. Ordinary work cannot use the pool. |

## Emergency shutdown architecture

**Inputs** are a manual command or automatic safety signal, actor, reason, clock, system version, pending work and remaining emergency capacity. **Outputs** are a durable pause, cancelled work, a bounded notice attempt and an explicit recovery state. Inject the control port into Tick and the command handlers. Only the deployment adapter can disable the scheduling authority.

```go
type ShutdownControl interface {
	Pause(ctx context.Context, actor, reason string) error
	Resume(ctx context.Context, actor string) error
	HardStop(ctx context.Context, actor, reason string) error
}
```

1. Authorize the actor or identify the governor signal. Conditionally set `SYS/STATE.paused`, manual flag when applicable, actor, reason, time and version. Check this key at tick entry and before every reservation. If the store is unavailable, deny work in memory, cancel the tick and escalate to the operator. Persist the incident once storage is trustworthy.
2. Apply each control below. Share the same state and idempotent transition identity across the scheduler, workers and integrations.
3. Continue only bounded recovery checks while soft-paused. Use a single budgeted Telegram poll per tick with a configured update cap and deadline. Avoid a retry loop. If even the next poll and invocation cannot fit, use reserved shutdown capacity to disable scheduling. If control accounting is unsafe, require an external manual stop.
4. Reopen only through the recovery checks below. A pause cannot create a fresh pool or clear usage.

| Shutdown requirement | Concrete effect |
|---|---|
| Stop new reservations | The conditional state check denies every ordinary hold, including a request racing a pause. |
| Reject discovery | Reject source candidates, discovery tasks and ordinary run requests before enqueue. |
| Cancel HTTP processing | Cancel the shared work context, stop dispatch, close bodies and abandon unfinished snapshots. |
| Suspend ordinary notifications | Stop outbox claims and preserve pending intents. Mark ambiguous sends uncertain. |
| Disable nonessential integration workflows | Suspend event production, pulls and workflow-triggered work. Require optional n8n to stop scheduling and retrying on pause. Preserve its cursor. |
| Suspend ordinary scheduler execution | Return before selection. Stop the local ticker's ordinary work, suspend a CronJob for a hard stop or disable the single AWS schedule. |
| Preserve important state | Fence writers, retain offsets, membership, application history and ledger, settle known usage and let uncertain holds settle in full. |
| Record the shutdown reason | Persist reason, actor, transition time and version in `SYS/STATE`. Expose sanitized status to authorized controls. |
| Attempt emergency Telegram notice | Reserve from the emergency pool, claim the transition version once before sending and account for the attempt. Suppress duplicate sends even after ambiguous failure. |

| Manual control | Authorized effect |
|---|---|
| `/pause` | Latch manual pause. A repeated command is idempotent. |
| `/resume` | Request validated release of the manual latch. Remain paused if unsafe. |
| `/budget` | Return bounded cached usage, holds, projection, remaining headroom and snapshot age. |
| `/health` | Return mode, reason, lease status and last successful checks without launching collection. |

Process commands only for allowlisted Telegram users. For optional n8n, use authenticated private commands or an IAM-authorized Lambda invocation in AWS mode. The [n8n AWS Lambda node](https://docs.n8n.io/integrations/builtin/app-nodes/n8n-nodes-base.awslambda/) can invoke a function with AWS credentials. No workflow writes domain tables. Resume workflows only after validated backend recovery.

**Hard stop and recovery procedure**

1. On AWS restrict emergency update permission to this one schedule. Disable it and confirm its disabled state. If self-disablement fails, an operator disables it through CLI or console. No Telegram poll can recover a disabled schedule. In local or Kubernetes deployments stop the authority and verify no worker is still dispatching.
2. Inspect state, restrictions on optional work, lease ownership, ledger, open holds and pending sends. Settle expired holds at full cost. Reconcile unavoidable usage, refresh provider data, verify all configured limits and correct the cause. Never zero counters to resume.
3. Use the authorized admin path while scheduling is off. Validate that one worst-case run and control headroom fit. Enforce the 30-minute margin and one-level recovery rule. For a manual pause require explicit `/resume` or its authorized admin equivalent. Keep unreliable systems paused.
4. Run one bounded check under the same lease and governor. Verify offset, mode, budget and settlement. Re-enable exactly one scheduling authority manually through CLI or console after a hard stop. Monitor the next tick before resuming optional integrations.

Configure AWS scheduler and asynchronous retries to zero, event age 60 s and timeout `15 s < 60 s`. Request reserved concurrency one when possible. [Reserved concurrency](https://docs.aws.amazon.com/lambda/latest/dg/configuration-concurrency.html) permits at most unreserved account concurrency minus 100, so one requires at least `100 + 1 = 101` unreserved. [New accounts can have reduced quotas](https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html). If refused, retain the database lease, zero retries and short timeout and request a quota increase.

The [AWS Free plan](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier.html) prevents charges until upgrade and ends after at most six months or earlier credit exhaustion. The Paid plan has no hard zero-cost cap. [Budget notifications](https://aws.amazon.com/aws-cost-management/aws-budgets/pricing/) supplement the local governor. [Billing data refreshes at least daily](https://docs.aws.amazon.com/cost-management/latest/userguide/budgets-best-practices.html), so budget alerts cannot provide synchronous admission control.

| Case | Setup | Expected result |
|---|---|---|
| Pause during fetch | Authorized pause races with dispatch and a notification | New grants fail, cancel in-flight contexts, keep unsent work, settle uncertain costs conservatively. |
| Repeated command | Replay the same pause update | One transition and at most one emergency send attempt. Offset never moves backwards. |
| Unauthorized actor | Unknown Telegram ID or unauthenticated workflow requests resume | No state change or disclosure. |
| Integration bypass | n8n requests a run while paused | Reject before enqueue. No alternate scheduler or direct writes. |
| Depleted pool | Even the next bounded poll will not fit | No send loop. Escalate to hard stop and manual recovery. |
| Unsafe resume | Manual resume with stale usage or unreadable ledger | Remain paused. No ordinary reservations. |
| Hard stop | Schedule disabled, operator restores validated headroom | Manual recovery restores one authority. A single controlled tick verifies the lease and budget before ordinary work resumes. |

## Open assumptions

- Unverified assumption — validate EWMA smoothing, daily tier allocations, retry delay, configured fetch and message budgets, tracking-parameter rules, similarity threshold and lexicons against fixtures and workload measurements.
- Unverified assumption — the region membership lists (`emea`, `europe`, `eu`, `dach`, `benelux`, `nordics`, `americas`, `north america`, `latam`, `apac`) are a local convention restricted to the country codes the country table recognizes. No cited source defines them. `europe` omits the transcontinental `RU` and `TR`; `emea` adds only `TR`, `IL`, `AE`, `ZA` beyond Europe; `americas`, `north america`, `latam` and `apac` list only the members present in the country table. A candidate country outside these lists does not satisfy the region.
- Unverified assumption — the matcher resolves country and region words through the default tables in `internal/domain/normalize`, because `Evaluate` receives no lexicon. A custom lexicon changes which region names normalization records, not the membership the matcher applies.
- Unverified assumption — a remote location word that is neither a country nor a region (a city or an unknown name) is recorded as a restriction and resolved as unknown, so a remote job naming only a city is not confirmed compatible for a candidate with no matching accepted place.
- Unverified assumption — the three-host model, one request per board, scenario D mix, mean 150 KB board and 400 ms fetch latency are planning inputs. Measure retries, pages, body sizes and timeouts.
- Unverified assumption — verify the legacy versus credit-based AWS account cutoff, regional account eligibility, sharing of Lambda allowances between x86 and Arm and current GB-second prices. No paid price is assumed.
- Unverified assumption — verify whether secondary-index capacity counts against the DynamoDB allowance, whether monthly outbound transfer has a 100 GB allowance and whether a quota increase is free. Do not rely on a specific new-account concurrency limit.
- Unverified assumption — verify GetFreeTierUsage freshness; calls are free of charge ([AWS announcement, 2023-11-26](https://aws.amazon.com/about-aws/whats-new/2023/11/aws-free-tier-usage-getfreetierusage-api)). The reconciliation model allows for 24 h of reporting lag. Validate account-wide activity, measurement precision and forecast window before relying on projections.
- Unverified assumption — verify the 400-byte summary estimate and whether WARN system logging suppresses platform START, END and REPORT lines.
- Unverified assumption — verify actual Greenhouse, Lever and Ashby limits and ETag and Last-Modified support. Local request rates are policy choices.
