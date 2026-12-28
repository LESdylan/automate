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
| Period item | Stores `claimed` (used plus outstanding reservations) and `used` per resource |
| `Reserve(id, cost)` | One transaction: create reservation `id` if absent, add `cost` to `claimed` under the condition `claimed <= cutoff - cost` for every resource; the same `id` returns the existing reservation |
| `Commit(id, actual)` | One transaction: reservation open to committed, `claimed += actual - reserved`, `used += actual` |
| `Release(id)` | Allowed only for a reservation whose work provably never started |
| Expiry | Expired open reservations are settled as fully used; a crash never returns capacity |
| Account-wide usage | `effective = max(local used this month, provider actual + local used in the last 24 h)` |
| Mode | Worst of utilization and forecast, where `forecast = used + recent velocity x time left` |
| Staleness | Provider usage older than 36 h caps the mode at RESTRICTED; older than 72 h forces PAUSED |
| Fail closed | Ledger unreadable forces PAUSED; a manual pause stays until `/resume` |

Mode thresholds: NORMAL below 50%, OPTIMIZED 50-70%, RESTRICTED 70-80%, CRITICAL 80-90%, PAUSED at or above 90%. Recovery moves one level at a time after 30 minutes of margin.

The kill switch is checked first in every tick and before every reservation. `SYS/STATE` holds `paused`, reason, actor and time. On AWS an emergency-control permission scoped to the one schedule lets the function disable its own schedule; recovery is then manual.

## Consequences

| Effect | Detail |
|---|---|
| Positive | Capacity is claimed before work starts, so a crash or a timeout cannot overspend |
| Positive | Idempotent reservations make duplicate invocations and retries harmless |
| Positive | The `max` rule over-counts on purpose and never double-counts more than one day |
| Positive | The library is reusable outside this application because it depends on no domain type |
| Negative | Pessimism reduces coverage: a refused reservation means fewer sources fetched this tick |
| Negative | A crash consumes the full reserved amount even when no work happened, which is the intended direction of the error |
| Negative | Governance itself costs about 8 WCU per tick and must be reserved first |
| Negative | Stale provider data forces a degraded mode even when the account is healthy |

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
