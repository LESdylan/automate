# Capacity and cost model

## Method and inputs

Normal and worst-case cost calculations use a 31-day month, one active AWS stack and the binding scenario estimates. A and B describe the MVP. C and D test future demand with shared collection across users. **Unverified assumption** applies to every workload estimate below. These estimates need replacement with measurements. Configured limits are design decisions. External allowances use the linked price pages.

| Symbol | Definition and units | Basis |
|---|---|---|
| T, H, S | T = 31 × 24 × 60 = 44,640 ticks, H = 31 × 24 = 744 hours, S = H × 3,600 = 2,678,400 seconds | Planning interval |
| U, N | Users and companies, one board per company shared by all users | Unverified assumption W |
| h, m, n, l | Counts at 5, 20, 60 and 240 minute intervals. Sum = N. | Configured intervals, Unverified assumption W for mix |
| R, P | Board requests/hour R = 12h + 3m + n + l/4. Monthly demand P = R × H. | Unverified assumption W for one request per sync and stable mix |
| F | Actual monthly board attempts including extra pages, redirects and retries. F ≤ min(demand including extras, 72T). | Design ceiling under host policy |
| t, b | Average function seconds per tick and average downloaded bytes per board request b = 150 KB. Average fetch latency 400 ms. | Unverified assumption W |
| r, w | Source read units per tick and average write units per second across the workload | Unverified assumption D |
| J | Initial retained job footprint = N × 50 jobs × 1.3 KB per job including related data. Decimal KB, MB and GB. | Unverified assumption D |
| q, a, y | Mean outbound bytes per board attempt, other monthly outbound bytes and other monthly inbound bytes, including commands and telemetry | Unverified assumption N, quantities unknown |
| M, K | M = monthly eligible, distinct post-baseline alerts per user before delivery caps. K = configured message cap per tick. | Unverified assumption V, quantities unknown |

One Lambda invocation handles many HTTP requests. Model board traffic separately from one [Telegram poll](https://core.telegram.org/bots/api) per healthy tick, delivery attempts, command replies, administrative calls and monitoring. Total external calls = F + polls + message attempts + other external calls. A poll or command inside a tick adds time and bytes without adding a scheduled invocation.

**Physical limits.** Usable time = 15 − 3 = 12 s. Three equally loaded provider hosts × 2 requests/s × 12 s = 72 requests/tick, or 72 × 60 = 4,320/hour and 72 × T = 3,214,080/month. Each host gets at most 2 × 12 = 24 sustained attempts per tick in this model. Burst tokens do not raise the planning ceiling. The concurrency check is 8 slots ÷ 0.4 s = 20 requests/s under W, above the 3 × 2 = 6 requests/s host ceiling. Skew, slower responses and non-fetch work reduce throughput.

**Database accounting.** The scenario table implies about 32 sources per read unit (500 ÷ 16 ≈ 31 and 1,000 ÷ 31 ≈ 32). Use 32 × 250 B = 8,000 B as a planning approximation for the source partition. Retain the supplied rounded estimates and verify actual consumption per page. Total reads = T × r + measured membership, state, matching, command and accounting reads. Average w ≈ (8T + P + Δ) ÷ S, where Δ represents additional changed-job, outbox, command and other writes beyond one per successful sync. The scenario table supplies w. Infer the implied allowance for additional writes as Δ ≈ w × S − 8T − P. Rounding affects this residual. For incomplete work replace P with completed syncs. Size capacity against peak read and write units per second, including transaction overhead. The 12-second smoothing check r ÷ 12 is a lower bound. [Provisioned capacity](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/capacity-mode.html) is billed by configured hours.

| Scenario | Base write units/month = 8T + P | Implied additional write units/month at the supplied rate |
|---|---|---|
| A | 357,120 + 282,720 = 639,840 | 0.24 × S − 639,840 ≈ 2,976 |
| B | 357,120 + 807,240 = 1,164,360 | 0.46 × S − 1,164,360 ≈ 67,704 |
| C | 357,120 + 1,480,560 = 1,837,680 | 1 × S − 1,837,680 ≈ 840,720 |
| D at full demand | 357,120 + 10,081,200 = 10,438,320 | Above 4 × S − 10,438,320 = 275,280 |

**Storage growth.** J estimates growth from an empty job store to the modeled population. Subsequent monthly job growth G = (jobs added − jobs physically deleted) × 1.3 KB. Total storage = J + cumulative G + measured non-job data, including history, events, reservations, ledger and delayed deletions. The excerpt is at most 1 KB. The additional bytes represent related records. There are no secondary indexes.

**Delivery and optional work.** Notification deliveries B(U) ≤ min(U × M, T × K, T × 12 × U) assuming one chat per user and one send per second per chat within the usable window. Allow for [Telegram rate limits](https://core.telegram.org/bots/faq), retries and command replies separately. Initial baseline alerts = 0. Optional workflow executions = enabled events × executions per event including retries. Inferences = eligible jobs × enabled inference passes. Both multipliers are zero in all four baseline scenarios.

## Fixed monthly consumption

| Resource | Monthly normal or worst-case formula | Allowance and interpretation |
|---|---|---|
| Scheduler | One schedule × T = 44,640 invocations, zero scheduler retries | 44,640 ÷ [14,000,000](https://aws.amazon.com/eventbridge/pricing/) ≈ 0.319% |
| Lambda requests | One function × T = 44,640 scheduled calls, zero async retries | 44,640 ÷ [1,000,000](https://aws.amazon.com/lambda/pricing/) = 4.464% |
| Lambda compute | Normal T × t × 0.25 GB. Worst T × 15 × 0.25 = 167,400 GB-s. The ledger stores whole GB-s, so the reservation is ceil(15 × 0.25) = 4 GB-s per tick and T × 4 = 178,560 GB-s of reservations per month. | 167,400 ÷ [400,000](https://aws.amazon.com/lambda/pricing/) = 41.85%. Reservations 178,560 ÷ 400,000 = 44.64% |
| DynamoDB | 10 × H = 7,440 RCU-hours and 15 × H = 11,160 WCU-hours. Secondary capacity = 0 × H. | [25 RCU, 25 WCU and 25 GB per Region and payer](https://aws.amazon.com/dynamodb/pricing/provisioned/). Shares 10/25 = 40% and 15/25 = 60%. |
| Governance | About 8 write units × T = 357,120 write units, or 8 ÷ 60 ≈ 0.133 WCU/s on average | Included in w. No separate per-write charge in the provisioned estimate. |
| Logs | T × 400 B = 17.856 MB ≈ 18 MB ingested. Seven days × 1,440 × 400 B = 4.032 MB retained before extra lines. | Ingestion = 17.856 ÷ [5,000 MB](https://aws.amazon.com/cloudwatch/pricing/) ≈ 0.357%. Add actual system logs, archive usage and scans. Unverified assumption L. |
| Network ceiling | Maximum accepted board body bytes = F × 8 MB ≤ 3,214,080 × 8 MB = 25,712,640 MB | Application body cap only. Meter actual traffic in both directions. |
| Operations | T × 1 = 44,640 healthy command polls. Additional function calls = manual + test + integration + retry calls. Additional compute = sum of each call's GB × seconds. | Baseline extra calls = 0 under X. Polling, governor and monitoring time inside the function are included in t. |
| Deployment and monitoring | Local package and state, 0 hosted artifacts, 0 custom metrics, 0 dashboards, 1 + 1 = 2 notification-only budgets, standard parameters only | [Budgets](https://aws.amazon.com/aws-cost-management/aws-budgets/pricing/) and [standard Parameter Store throughput](https://aws.amazon.com/systems-manager/pricing/) add zero under these conditions. Check ancillary costs under X. |

For a quantity x and applicable remaining allowance f, define excess E(x,f) = max(0, x − f). Estimated incremental cost = sum of each billable excess × its applicable unit rate, plus any separately priced services. For provisioned capacity sum excess for each hour. For storage use the applicable billed storage over time. Do not mix incoming board data with transfer out. Verify rates and shared usage against [Lambda](https://aws.amazon.com/lambda/pricing/), [Scheduler](https://aws.amazon.com/eventbridge/pricing/), [DynamoDB](https://aws.amazon.com/dynamodb/pricing/provisioned/) and [CloudWatch](https://aws.amazon.com/cloudwatch/pricing/) before deployment. No credits enter the calculation.

## Scenario A

One user, 100 companies. Unverified assumptions W, D, N, V, L and X apply.

| Metric | Formula and result |
|---|---|
| Board requests | 20 × 12 + 30 × 3 + 50 + 0/4 = 380/hour. 380 ÷ 60 ≈ 6.3/minute. 380 × 24 = 9,120/day. 380 × 744 = 282,720/month. |
| Monthly scheduler and function invocations | 31 × 24 × 60 = 44,640 scheduled. 44,640 × 1 = 44,640 function calls. |
| Average and worst execution | 2.5 s average input gives T × 2.5 = 111,600 s/month. Worst 12 + 3 = 15 s/tick. |
| Lambda compute | 111,600 × 0.25 = 27,900 GB-s, 27,900 ÷ 400,000 ≈ 7%. Worst T × 3.75 = 167,400 GB-s. |
| Database reads and writes | 100 × 250/8,000 ≈ 3 read units/tick. 3T = 133,920 source units. (357,120 + 282,720 + Δ)/S ≈ 0.24 WCU/s, or 0.24S ≈ 642,816 write units. |
| Required provisioned capacity | Source minimum 3/12 = 0.25 RCU, average writes 0.24 WCU/s. Budget 10 RCU and 15 WCU for peaks and other work. |
| Storage growth and indexes | 100 × 50 × 1.3 KB = 6.5 MB initially, then G/month. 0 indexes × J = 0 MB, 0 RCU and 0 WCU. |
| Network | 282,720 × 150 KB = 42.408 GB board input plus y. Body ceiling at this count = 282,720 × 8 MB. Output = 282,720q + a bytes. |
| Logs | T × 400 B = 17.856 MB ingested. 7 × 1,440 × 400 B = 4.032 MB retained. |
| n8n and optional AI | Events × 0 = 0 workflow executions. Eligible jobs × 0 = 0 inferences. |
| Notifications | B(1) ≤ min(M, 44,640K, 535,680) per month. Baseline 1 × 0 = 0. |
| Estimated infrastructure cost | Zero within always-free allowances. E(27,900, 400,000) = 0 GB-s and all other modeled billable excesses = 0 under X. |

## Scenario B

One user, 500 companies. Unverified assumptions W, D, N, V, L and X apply.

| Metric | Formula and result |
|---|---|
| Board requests | 40 × 12 + 110 × 3 + 250 + 100/4 = 1,085/hour. 1,085 ÷ 60 ≈ 18/minute. 1,085 × 24 = 26,040/day. 1,085 × 744 = 807,240/month. |
| Monthly scheduler and function invocations | 31 × 24 × 60 = 44,640 scheduled. 44,640 × 1 = 44,640 function calls. |
| Average and worst execution | 5 s average input gives T × 5 = 223,200 s/month. Worst 12 + 3 = 15 s/tick. |
| Lambda compute | 223,200 × 0.25 = 55,800 GB-s, 55,800 ÷ 400,000 ≈ 14%. Worst T × 3.75 = 167,400 GB-s. |
| Database reads and writes | 500 × 250/8,000 ≈ 16 read units/tick. 16T = 714,240 source units. (357,120 + 807,240 + Δ)/S ≈ 0.46 WCU/s, or 0.46S ≈ 1,232,064 write units. |
| Required provisioned capacity | Source minimum 16/12 ≈ 1.33 RCU, average writes 0.46 WCU/s. Spread reads over the tick within 10 RCU and 15 WCU. |
| Storage growth and indexes | 500 × 50 × 1.3 KB = 32.5 MB initially (about 32 MB in the scenario table), then G/month. 0 indexes × J = 0 MB, 0 RCU and 0 WCU. |
| Network | 807,240 × 150 KB = 121.086 GB board input plus y. Body ceiling at this count = 807,240 × 8 MB. Output = 807,240q + a bytes. |
| Logs | T × 400 B = 17.856 MB ingested. 7 × 1,440 × 400 B = 4.032 MB retained. |
| n8n and optional AI | Events × 0 = 0 workflow executions. Eligible jobs × 0 = 0 inferences. |
| Notifications | B(1) ≤ min(M, 44,640K, 535,680) per month. Baseline 1 × 0 = 0. |
| Estimated infrastructure cost | Zero within always-free allowances. E(55,800, 400,000) = 0 GB-s and all other modeled billable excesses = 0 under X. |

## Scenario C

100 users, 1,000 companies. Unverified assumptions W, D, N, V, L and X apply. This estimate requires shared fetches, bounded delivery and slower lower tiers when work spills over.

| Metric | Formula and result |
|---|---|
| Board requests | 60 × 12 + 240 × 3 + 500 + 200/4 = 1,990/hour. 1,990 ÷ 60 ≈ 33/minute. 1,990 × 24 = 47,760/day. 1,990 × 744 = 1,480,560/month before reductions. |
| Monthly scheduler and function invocations | 31 × 24 × 60 = 44,640 scheduled. 44,640 × 1 = 44,640 function calls. |
| Average and worst execution | 10 s average input gives T × 10 = 446,400 s/month. Worst 12 + 3 = 15 s/tick. |
| Lambda compute | 446,400 × 0.25 = 111,600 GB-s, 111,600 ÷ 400,000 ≈ 28%. Worst T × 3.75 = 167,400 GB-s. |
| Database reads and writes | 1,000 × 250/8,000 ≈ 31 read units/tick. 31T = 1,383,840 source units. (357,120 + 1,480,560 + Δ)/S ≈ 1 WCU/s, or about 1S = 2,678,400 write units. |
| Required provisioned capacity | Source minimum 31/12 ≈ 2.58 RCU, average writes about 1 WCU/s. Hold at 10 RCU and 15 WCU, defer work when peaks exceed capacity. |
| Storage growth and indexes | 1,000 × 50 × 1.3 KB = 65 MB initially, then G/month plus user records. 0 indexes × J = 0 MB, 0 RCU and 0 WCU. |
| Network | 1,480,560 × 150 KB = 222.084 GB board input plus y. Body ceiling at this count = 1,480,560 × 8 MB. Output = 1,480,560q + a bytes before reductions. |
| Logs | T × 400 B = 17.856 MB ingested. 7 × 1,440 × 400 B = 4.032 MB retained. |
| n8n and optional AI | Events × 0 = 0 workflow executions. Eligible jobs × 0 = 0 inferences. |
| Notifications | B(100) ≤ min(100M, 44,640K, 53,568,000) per month before bulk throttling. Baseline 100 × 0 = 0. |
| Estimated infrastructure cost | Zero within always-free allowances with slower tiers. E(111,600, 400,000) = 0 GB-s and other modeled billable excesses = 0 under X. |

## Scenario D

1,000 users, 10,000 companies. Unverified assumptions W, D, N, V, L and X apply. The requested coverage exceeds always-free capacity. The configured stack leaves work unfinished.

| Metric | Formula and result |
|---|---|
| Board requests | 200 × 12 + 1,800 × 3 + 5,000 + 3,000/4 = 13,550/hour. 13,550 ÷ 60 ≈ 226/minute. 13,550 × 24 = 325,200/day. 13,550 × 744 = 10,081,200/month demanded. |
| Monthly scheduler and function invocations | 31 × 24 × 60 = 44,640 scheduled. 44,640 × 1 = 44,640 function calls at the cap. |
| Average and worst execution | Average reaches the 12 + 3 = 15 s worst case. T × 15 = 669,600 s/month with backlog. |
| Lambda compute | 669,600 × 0.25 = 167,400 GB-s for both average and worst capped execution, 167,400 ÷ 400,000 ≈ 42%. |
| Database reads and writes | 10,000 × 250/8,000 ≈ 312 read units/tick. Full reads require 312T = 13,927,680 source units. (357,120 + 10,081,200 + Δ)/S > 4 WCU/s for full demand, above 4S = 10,713,600 write units. |
| Required provisioned capacity | Source minimum 312/12 = 26 RCU before other reads, exceeding configured 10. Estimated write bursts exceed 15 WCU. Required peak WCU = maximum measured one-second write demand, still unknown. |
| Storage growth and indexes | 10,000 × 50 × 1.3 KB = 650 MB at full population, then G/month plus user records. 0 indexes × J = 0 MB, 0 RCU and 0 WCU. |
| Network | Demand 10,081,200 × 150 KB = 1,512.18 GB board input. At the request ceiling 3,214,080 × 150 KB = 482.112 GB plus y. Body ceiling = 3,214,080 × 8 MB. Output = Fq + a bytes. |
| Logs | Capped T × 400 B = 17.856 MB ingested. 7 × 1,440 × 400 B = 4.032 MB retained before timeout and error lines. |
| n8n and optional AI | Events × 0 = 0 workflow executions. Eligible jobs × 0 = 0 inferences. |
| Notifications | B(1,000) ≤ min(1,000M, 44,640K, 535,680,000) per month before bulk throttling. Baseline 1,000 × 0 = 0. |
| Estimated infrastructure cost | Full coverage exceeds allowances. Under the same sustained throughput model, compute excess ≥ 20,050 GB-s and full partition reads would require at least 744 excess RCU-hours at fixed provisioned capacity. See derivation below. |

The capped function cannot complete 13,550 − 4,320 = 9,230 requests/hour, or 9,230 × 744 = 6,867,120 requests/month. This is a work deficit. The requests left in the queue consume no Lambda time until attempted.

For a full-coverage comparison, allow all available seconds for fetches at six requests/s with the same memory and no overhead. Demand requires 10,081,200 ÷ 6 = 1,680,200 compute seconds, or 1,680,200 × 0.25 = 420,050 GB-s. Excess = 420,050 − 400,000 = **20,050 GB-s** even in that optimistic model. Serving the entire source query every 12-second work window at 26 fixed RCU requires (26 − 25) × 744 = **744 RCU-hours** beyond the regional allowance. This assumes the rounded source-read estimate and no competing usage. Write excess remains E(required WCU, 25) × 744 for fixed capacity. A burst above 15 alone does not establish a breach of 25.

Full-demand estimate = compute excess × [Lambda GB-second rate](https://aws.amazon.com/lambda/pricing/) + excess capacity-hours × applicable [DynamoDB rates](https://aws.amazon.com/dynamodb/pricing/provisioned/) + other verified overages. These quantities describe a hypothetical expansion. The approved stack stays fixed and must shed load.

## Container equivalents

Use one worker and one scheduling authority. Measure CPU seconds, peak resident memory, container and pod counts, volume growth, scheduled jobs and retries. A resource request is a scheduling input. A limit bounds execution. Neither measures consumption.

| Scenario | CPU request / limit | Memory request / limit | Sizing decision |
|---|---|---|---|
| A | 1 × 50m / 1 × 500m | 1 × 64Mi / 1 × 256Mi | One replica. Test 380 requests/hour. |
| B | 1 × 50m / 1 × 500m | 1 × 64Mi / 1 × 256Mi | One replica. Test 1,085 requests/hour and peak buffers. |
| C | 1,000 × measured CPU seconds per tick ÷ 60 in millicores | Measured peak working set for 100 profiles plus buffers | Benchmark 1,990 requests/hour under the A/B limits first. Reduce tiers on saturation. |
| D | 1,000 × measured CPU seconds per completed minute of demand ÷ 60 in millicores | Measured peak working set for 1,000 profiles plus buffers | Full coverage fails the fetch budget. Extra CPU cannot raise the host policy. |

For A/B the CPU request corresponds to 0.05 × 60 = 3 CPU seconds per minute and the limit to 0.5 × 60 = 30 CPU seconds across a full minute. Wall time includes I/O waits. C/D CPU and memory requirements remain unknown until load tests under Unverified assumption V. For kind use ResourceQuota, LimitRange, one non-overlapping CronJob and bounded retries. Budget persistent storage separately using the growth formula above.

## When coverage must be reduced

1. Recompute demand with actual pages, retries, host distribution and latency. Spread due times and carry overflow forward whenever one host exceeds 24 sustained requests per tick, total demand exceeds 72, the remaining deadline is insufficient or a provider imposes a tighter restriction.
2. For C, doubling normal and low intervals reduces nominal work to 60 × 12 + 240 × 3 + 500/2 + 200/8 = 1,715 requests/hour. For D, cut at least 9,230 ÷ 13,550 ≈ 68.1% of demand at the modeled ceiling. Even high and medium alone require 200 × 12 + 1,800 × 3 = 7,800/hour. High alone requires 2,400/hour before host skew. Reduce the registry or read frequency too if the partition cannot fit.
3. Compare current and forecast utilization with the [governor thresholds](aws.md#infrastructure-level-cost-protection). Slow normal and low at 50%, skip low and optional work at 70%, keep high only at 80% and pause ordinary work at 90%. For example, 400,000 × 0.90 = 360,000 GB-s before shared usage. Preserve emergency capacity only up to 95%.
4. Reject a reservation if any resource cannot fit its worst case. Pause on unreliable accounting and disable the schedule when fixed costs threaten the emergency allocation. Reassess coverage or seek a separately approved deployment if measured demand remains too high.

## Open assumptions

| ID | Status | What to measure or verify |
|---|---|---|
| W | Unverified assumption | Company and user counts, tier mixes, stable intervals, one board request per sync, three balanced hosts, 150 KB responses, 400 ms latency and average tick times of 2.5, 5, 10 and 15 s. Verify real provider GET limits, cache validators, pagination and retry rates. |
| D | Unverified assumption | Source records near 250 B, approximate read-unit conversion, rounded source reads of 3, 16, 31 and 312, governance near eight writes/tick and write rates of 0.24, 0.46, about 1 and above 4 WCU/s. Verify the inferred 32 sources per read unit, peaks, Δ, 50 retained jobs/company, 1.3 KB/job, churn, expiry lag, user data and index accounting. |
| N | Unverified assumption | Outbound and ancillary byte volumes, traffic classification and the reported 100 GB monthly transfer-out allowance are unverified. Assume no transfer charge only after checking actual terms and volumes. |
| V | Unverified assumption | Match and change rates, chat distribution, per-tick delivery capacity, retries, workflow fan-out and inference volumes require observation. Benchmark CPU and memory before relying on A/B sizing or assigning C/D limits. |
| L | Unverified assumption | A 400-byte summary per tick and suppression of platform START, END and REPORT lines by JSON system level WARN need measurement. Verify retention, scans and timeout logs. |
| X | Unverified assumption | One eligible stack with sufficient unused allowances, no extra functions or paid services, zero ancillary charges and all unmodeled work within margins. Verify [account and billing uncertainties](aws.md#open-assumptions), including Arm sharing, usage API charges and lag, encryption, deployment artifacts and monitoring. |
