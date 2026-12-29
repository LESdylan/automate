# 0004 Independent resource governor with pessimistic reservations

## Status

Accepted

## Context

Application accounting alone cannot prevent spend: infrastructure consumes resources before application code runs, and billing information arrives late. "AWS billing data, which Budgets uses to monitor resources, is updated at least once per day" (https://docs.aws.amazon.com/cost-management/latest/userguide/budgets-best-practices.html). A Free plan lasts "up to six months" and a Paid plan is pay-as-you-go beyond credits, so zero cost is a design target with no hard cap (https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier.html). The system must fail safely when quota information is uncertain.

## Decision

An independent library, `pkg/resourcegovernor`, that never imports `internal/` and declares its own `Store` port.

| Element | Rule |
|---|---|
| Resource | A named counter with a unit, a period (month or day), a limit, a class (billing quota, service limit, local limit, application limit, external API limit) and a safety cutoff |
| Cutoff | Default 90% of the limit; an emergency pool reaches 95% |
| Period item | `claimed = used + outstanding reservations`. Keep opened markers for this and the previous UTC month, today and the two preceding UTC days, and all periods referenced by open holds. Always use an existing counter. Only an absent counter without a marker means zero. A missing marked counter returns `ErrUnreliable`. |
| Admission clock | Use the later of UTC now and the last recorded action. Reads and admissions return `ErrUnreliable` when UTC now is more than one minute behind `LastActedAt`. A positive `MaxClockAdvance` rejects any ordinary operation with `now > LastActedAt + MaxClockAdvance` before settlement or other writes. Zero disables the forward bound. The first action establishes the clock. |
| State changes | Persist `LastActedAt` with each action, including a change to mode, recovery margin or pause during a read. Reads with no state change and empty expiry sweeps write nothing. |
| Retention | Use the action time stored before the call to prune period markers and run local retention. A reset skips cleanup. Further writes from one reading cannot use that reading as a cleanup cutoff. Retries of one call keep the cut-off of the first attempt, so no write inside a call cleans up with a time that call persisted. |
| Clock recovery | Only `ResetClock(ctx, now, actor, reason)` can move `LastActedAt` backwards. One conditional state write sets the clock, a manual pause, the mode `PAUSED` and a recovery margin starting at the reset time, whatever the wrong readings did to the mode. Every recovery step taken under the wrong clock is therefore undone. `Resume` is refused until one full recovery hold has elapsed and the mode leaves `PAUSED`. Follow [Governor clock reset](../runbooks/local.md#governor-clock-reset) before resuming. |
| `Reserve(id, cost)` | Atomically create the hold and increase each claim if `claimed <= cutoff - cost` and effective usage leaves enough capacity. Replaying the same request returns the existing hold. A replayed ID whose settled hold has passed its 7-day retention returns `ErrConflict` even while the row still exists. |
| `MarkStarted(id)` | A start attempt after a UTC day or month rollover permanently blocks that hold from starting. The hold remains open and charged to its original periods until release, commit or expiry. |
| `Commit(id, actual)` | Before expiry, a missing amount defaults to the reserved amount for started work and zero otherwise. An explicit zero stays zero. Apply `claimed += charge - reserved` and `used += charge` atomically. |
| `Release(id)` | Allowed only for a reservation whose work provably never started |
| Expiry | At or after expiry, charge `max(reserved, actual)` per resource. After automatic settlement, add only any increase. An overrun triggers a manual pause. A sweep lists every expired hold, continues past a hold it cannot settle and returns the joined errors, so one unreadable hold neither blocks the others nor passes the call. |
| DynamoDB recovery | The table layout starts at this version. Use a fresh table and a single layout for all writers. There is no in-place upgrade from the earlier hold layout. Query open holds in `RSV#OPEN`. Settlement removes that copy atomically and retains the reservation by ID for seven days. |
| Ledger | Aggregate nonzero commits by UTC hour, with at most `24 h / 1 h = 24` buckets per day. Read through the latest ledger day ever written, even after a reset. Count a bucket with a future last timestamp at the current time. |
| SQL retention | SQLite and PostgreSQL keep hourly detail for twice the sum of the default hard age and provider lag, calculated as `2 × (72 h + 24 h) = 192 h = 8 days` from UTC midnight. Daily totals remain for 13 months. If only a daily total remains, count the whole day when it overlaps the window. |
| Account-wide usage | `effective = max(local used this month, provider actual + local usage since window start)`. Round `min(now - 24 h, sampled at - provider lag)` down to the UTC hour. The default lag is 24 h. |
| Mode | Use the worst utilization or forecast including outstanding claims. The local forecast is `effective + ceil(usage in the last 24 h × time left / 24 h)`. |
| Staleness | Provider usage older than 36 h caps the mode at RESTRICTED; older than 72 h forces PAUSED |
| Fail closed | Ledger unreadable forces PAUSED; a manual pause stays until `/resume` |

Mode thresholds: NORMAL below 50%, OPTIMIZED 50-70%, RESTRICTED 70-80%, CRITICAL 80-90%, PAUSED at or above 90%. Recovery moves one level at a time after 30 minutes of margin.

Without `MaxClockAdvance` only the first write after a wrong reading is protected. Retention uses the action time stored before the call, so that first write deletes nothing, but it persists the wrong time. A process that keeps running on the wrong clock then uses the stored time as its cut-off and can delete settled holds older than 7 days, ledger days older than 13 months and period markers older than the previous month or the two preceding days. Usage committed under the wrong clock is charged to future periods, so after a reset a resource with no provider snapshot under-reports it: `effective = max(local used this month, provider actual + local usage since window start)` loses the provider term, and the misplaced usage sits in a future month counter instead of the current one. A positive `MaxClockAdvance` refuses any ordinary operation beyond `LastActedAt + MaxClockAdvance` before settlement or other writes, so a clock outside the bound never persists.

The kill switch is checked first in every tick and before every reservation. `SYS/STATE` holds `paused`, reason, actor and time. On AWS an emergency-control permission scoped to the one schedule lets the function disable its own schedule; recovery is then manual.

## Consequences

| Effect | Detail |
|---|---|
| Positive | Capacity is claimed before work starts, so a crash or a timeout cannot overspend |
| Positive | Idempotent reservations make duplicate invocations and retries harmless |
| Positive | The overlap covers delayed provider data. At the hard age limit the default window covers `72 h + 24 h = 96 h`, plus any rounding to the start of the hour. |
| Positive | The library is reusable outside this application because it depends on no domain type |
| Negative | Pessimism reduces coverage: a refused reservation means fewer sources fetched this tick |
| Negative | A crash consumes the full reserved amount even when no work happened, which is the intended direction of the error |
| Negative | Governance itself costs about 8 WCU per tick and must be reserved first |
| Negative | Stale provider data forces a degraded mode even when the account is healthy |
| Negative | A clock reset parks the mode at PAUSED, so admission waits one recovery hold of 30 minutes after the reset before the first step down, and `30 x 4 = 120` minutes to reach NORMAL again |
| Negative | Without `MaxClockAdvance` a process that keeps running on a wrong clock can delete settled holds, ledger days and period markers, and charges usage to future periods |

Worked example for the Lambda compute resource in a 31-day month: `limit = 400,000 GB-s`, `cutoff = 0.9 x 400,000 = 360,000 GB-s`. A worst-case tick reserves `15 s x 0.25 GB = 3.75 GB-s`, so the number of worst-case ticks the cutoff admits is `360,000 / 3.75 = 96,000`, against `44,640` scheduled invocations. The binding constraint is therefore not the compute allowance in scenario A, where `44,640 x 2.5 x 0.25 = 27,900 GB-s` is 6.98% of the allowance; it is the forecast rule reacting to any other resource in the same account.

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Optimistic accounting after the work completes | Spend happens before detection; a crash leaves usage unrecorded |
| Relying on AWS Budgets alerts | Billing data is updated at least once per day, which is far too late to stop a burst; monitoring and notifications are free but not instantaneous (https://aws.amazon.com/aws-cost-management/aws-budgets/pricing/) |
| An in-memory token bucket | Lost on every Lambda cold start and on every container restart |
| A separate quota microservice | Adds an always-on cost, a network hop and a second failure domain |
| Cost Explorer for usage reads | Cost Explorer APIs are billed per request; `GetFreeTierUsage` is used instead, with its freshness treated as an unverified assumption |
| A hard spend cap enforced by a budget action | The first two action-enabled budgets are free but an action is not a guarantee of a zero-dollar cap; the project uses notification-only budgets and its own kill switch |
