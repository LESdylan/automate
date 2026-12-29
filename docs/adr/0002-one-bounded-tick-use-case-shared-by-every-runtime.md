# 0002 One bounded tick use case shared by every runtime

## Status

Accepted

Status update 2026-12-29: the code now runs control, usage and Telegram before the lease, then discovery, [AI](../architecture/ai-stage.md) (optional), [source discovery](../architecture/source-discovery.md) (optional), notify and heartbeat, and [webhook mode](../runbooks/telegram.md#webhook-mode) exists as an option.

## Context

Three scheduling authorities exist: EventBridge Scheduler on AWS, an internal ticker in `serve`, and a Kubernetes CronJob. Specification section 7 forbids maintaining three copies of the business logic. A Lambda invocation is bounded by a 15 s timeout, and a crash at any point must not return reserved capacity or duplicate a notification. Telegram commands must be answered without a public HTTP endpoint.

## Decision

One use case, `Tick`, bounded by a deadline of `timeout - 3 s`. With the binding 15 s timeout the usable budget is `15 - 3 = 12 s`. Its steps, in order:

| Step | Action |
|---|---|
| 1 | Read system state; stop if paused |
| 2 | Take the scheduler lease by conditional write |
| 3 | Settle expired reservations |
| 4 | Reserve the worst-case tick cost |
| 5 | Telegram `getUpdates` and command handling |
| 6 | Select due sources and fetch |
| 7 | Normalize, deduplicate, persist deltas |
| 8 | Match new or changed jobs |
| 9 | Drain the notification outbox |
| 10 | Append integration events |
| 11 | Commit actual usage, recompute mode, release the lease |

Scheduling authority per deployment: EventBridge Scheduler `rate(1 minute)` on AWS; an internal ticker in `serve`; a CronJob with `concurrencyPolicy: Forbid` on Kubernetes. n8n may only request a run through the API, and that request passes through the same lease and the same governor.

A paused tick still polls Telegram, so `/resume` remains reachable.

## Consequences

| Effect | Detail |
|---|---|
| Positive | Cost accounting, deduplication and notification ordering exist in exactly one place |
| Positive | The worst case is a fixed, reservable quantity: 1 Lambda request, `15 s x 0.25 GB = 3.75 GB-s`, 1 scheduler invocation, log bytes, HTTP requests and bytes, Telegram messages |
| Positive | Duplicate invocations are harmless: the lease admits one holder |
| Negative | Command latency is up to one scheduling interval, so up to 60 s; polling answers commands within one tick |
| Negative | Work that does not fit in 12 s waits for a later tick; the fetch ceiling is `12 s x 2 requests/s x 3 hosts = 72 requests per tick`, or `72 x 60 = 4,320 per hour` |
| Negative | Every step must be idempotent and must persist its own effect, which rules out an in-memory pipeline |

Monthly budget, with `31 x 24 x 60 = 44,640` scheduled invocations:

| Quantity | Formula | Result |
|---|---|---|
| Scheduler invocations | `44,640` against 14,000,000 free | 0.32% of the allowance (https://aws.amazon.com/eventbridge/pricing/) |
| Lambda requests | `44,640` against 1,000,000 free | 4.46% of the allowance (https://aws.amazon.com/lambda/pricing/) |
| Worst-case compute | `44,640 x 15 x 0.25` | 167,400 GB-s, 41.85% of 400,000 GB-s |
| Scenario A compute | `44,640 x 2.5 x 0.25` | 27,900 GB-s, 6.98% |
| Log volume | `44,640 x 400 B` | 17.9 MB against 5 GB free (https://aws.amazon.com/cloudwatch/pricing/) |

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Separate discovery, matching and notification workers | Three schedules, three reservations and three chances to overspend; also three copies of the same rules |
| A long-running worker on AWS | Requires always-on compute, which the zero-cost profile does not provide |
| An unbounded tick that runs until the source list is exhausted | The platform kills it mid-write; reservations would be settled as fully used on every overrun |
| Answering Telegram through a webhook | Requires public ingress and converts rejected requests into billed invocations; deferred |
| Letting n8n trigger work directly against the store | Bypasses the lease and the governor |
