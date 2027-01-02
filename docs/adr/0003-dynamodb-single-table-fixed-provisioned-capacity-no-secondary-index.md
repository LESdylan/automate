# 0003 DynamoDB single table with fixed provisioned capacity and no secondary index

## Status

Accepted

Status update 2026-12-29: a [PostgreSQL storage driver](../runbooks/local.md) exists for self-hosted use; the AWS runtime still requires DynamoDB.

## Context

The DynamoDB free tier grants 25 WCU, 25 RCU and 25 GB "each month on a per Region, per-payer account basis"; it "uses provisioned capacity", and on-demand mode receives only the 25 GB storage allowance (https://aws.amazon.com/dynamodb/pricing/provisioned/). Provisioned mode bills the capacity provisioned per hour, not the capacity consumed, and on-demand is the default mode (https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/capacity-mode.html). The allowance is shared with any other table in the same account and Region.

## Decision

One table, `jobradar`, no secondary index, fixed provisioned capacity of 10 RCU and 15 WCU, no autoscaling, no streams, no point-in-time recovery, no replicas. SQLite mirrors the same model for local and container deployments.

| Entity | PK | SK |
|---|---|---|
| Source | `SRC` | `<sourceID>` |
| Source membership | `SRC#<sourceID>` | `J#<externalID>` |
| Job | `JOB#<jobID>` | `META` |
| Dedup key | `DEDUP#<kind>#<hash>` | `<jobID>` |
| Company | `CO#<companyID>` | `META` |
| User, profile, preferences | `USER#<userID>` | `META`, `PROFILE`, `PREFS` |
| Job match | `USER#<userID>` | `MATCH#<invertedTime>#<jobID>` |
| Application, feedback | `USER#<userID>` | `APP#<jobID>`, `FB#<jobID>` |
| Notification outbox | `OUTBOX` | `<time>#<id>` |
| Integration event | `EVT` | `<sortable id>` |
| System state, lease, cursors | `SYS` | `STATE`, `LEASE#tick`, `CURSOR#<consumer>`, `TG#OFFSET` |
| Quota counters | `QUOTA` | `M#<yyyy-mm>`, `D#<yyyy-mm-dd>` |
| Reservation | `RSV` | `<reservationID>` |
| Usage ledger | `LEDGER#<yyyy-mm>` | `<day>` |
| Private task (open) | `TASK#OPEN` | `<taskID>` |
| Private task (done) | `TASK#DONE` | `<taskID>` |

Access is by query on a partition key, never by scan. Retention is by TTL: expired jobs 90 days, notifications 30 days, events 7 days, reservations 7 days after settlement, ledger 13 months. TTL deletion is asynchronous, so readers also filter by time.

## Consequences

| Effect | Detail |
|---|---|
| Positive | 10 RCU and 15 WCU leave 15 RCU and 10 WCU of the regional allowance for the account's other tables |
| Positive | A fixed reservation is a known hourly quantity, so the governor can reason about it |
| Positive | No secondary index removes the unverified question of whether index capacity counts against the allowance; the working assumption is that it does, because the allowance is per Region and account |
| Negative | Every access pattern must be designed into the keys; a new query shape needs a new item, not a new index |
| Negative | The whole source partition is read each tick, in pages |
| Negative | Scenario D does not fit the always-free allowances |

Source-partition read cost per tick, with about 250 B per source item and eventually consistent reads at 8 KB per RCU. The binding capacity table takes KB as 1,000 bytes and reports whole units; the figures below are those binding values:

| Scenario | Sources | Formula | RCU per tick |
|---|---|---|---|
| A | 100 | `100 x 250 B / 8 KB` | 3 |
| B | 500 | `500 x 250 B / 8 KB` | 16 |
| C | 1,000 | `1,000 x 250 B / 8 KB` | 31 |
| D | 10,000 | `10,000 x 250 B / 8 KB` | 312 |

Spread over the average tick duration of each scenario, the read rate is `3 / 2.5 = 1.2 RCU/s` in A, `16 / 5 = 3.2 RCU/s` in B, `31 / 10 = 3.1 RCU/s` in C and `312 / 15 = 20.8 RCU/s` in D. A, B and C stay inside the 10 RCU provisioned; C still needs slower tiers because of its request and write volume. D exceeds the provisioned read capacity by a factor of two and its write bursts exceed 15 WCU, so it must reduce coverage or leave the free tier.

Write cost: per-job writes happen only on change, an unchanged sync costs 1 WCU, and governance costs about 8 WCU per tick. Average WCU per second is 0.24 in A, 0.46 in B, about 1 in C, and above 4 with bursts beyond capacity in D.

Storage, at 50 jobs per company and 1.3 KB per job under the same convention: `100 x 50 x 1.3 KB = 6.5 MB` in A, 32 MB in B, 65 MB in C, 650 MB in D, all far below the 25 GB allowance.

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| On-demand billing mode | The default mode, but it receives only the storage allowance, not the 25 RCU and 25 WCU; also prohibited by the cost policy |
| A global secondary index for match ordering | Capacity accounting against the allowance is unverified, and every index write doubles write cost; the inverted-time sort key already returns newest first |
| One table per entity | Each provisioned table consumes its own capacity from the same regional allowance |
| Autoscaling capacity | Unbounded by construction; a traffic spike becomes a bill |
| Streams, point-in-time recovery, global tables | Premium features with no MVP requirement |
| RDS or a managed PostgreSQL | Prohibited resources in the cost model; PostgreSQL is deferred |
