# AWS feasibility and deployment

## Verified AWS free-tier analysis

The [Free plan](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier.html) prevents charges until upgrade, restricts some services and ends after at most six months or earlier if credits run out. Only Always Free offers are active on that plan. When it ends, AWS suspends the account and retains data for 90 days. [Always Free offers](https://aws.amazon.com/free/free-tier-faqs/) remain available to new and existing customers while they remain customers. A Paid plan can incur charges beyond allowances and credits. Exclude credits from the recurring budget.

There is **no hard zero-cost cap on the Paid plan**. The account can consume resources before the function checks its ledger. [Budget data updates at least daily](https://docs.aws.amazon.com/cost-management/latest/userguide/budgets-best-practices.html), so an alert can follow the charge. Review actual account eligibility, available services and shared usage before enabling the schedule.

The tables cover one active deployment over 31 days. Use T = 31 × 24 × 60 = 44,640 ticks and H = 31 × 24 = 744 hours. Share = modeled use ÷ allowance × 100%. Scheduled maxima exclude manual calls, unexpected traffic and other workloads. Where a maximum depends on measurements, the table gives a formula or a control threshold. A threshold alone cannot enforce the bill.

**AWS Lambda**

| Allowance | Our worst-case use | Share | Source URL |
|---|---|---|---|
| 1,000,000 requests/month | T × 1 = 44,640 scheduled requests | 44,640 ÷ 1,000,000 = 4.464% | [Lambda pricing](https://aws.amazon.com/lambda/pricing/) |
| 400,000 GB-s/month | T × 15 s × 0.25 GB = 167,400 GB-s | 167,400 ÷ 400,000 = 41.85% | [Lambda pricing](https://aws.amazon.com/lambda/pricing/) |

**Amazon EventBridge Scheduler**

| Allowance | Our worst-case use | Share | Source URL |
|---|---|---|---|
| 14,000,000 invocations/month | T × 1 schedule × 1 attempt = 44,640 | 44,640 ÷ 14,000,000 ≈ 0.319% | [EventBridge pricing](https://aws.amazon.com/eventbridge/pricing/) |

**Amazon DynamoDB**

| Allowance per Region and payer account | Our worst-case use | Share | Source URL |
|---|---|---|---|
| 25 provisioned RCU | 10 RCU × H = 7,440 RCU-hours | 10 ÷ 25 = 40% | [Provisioned pricing](https://aws.amazon.com/dynamodb/pricing/provisioned/) |
| 25 provisioned WCU | 15 WCU × H = 11,160 WCU-hours | 15 ÷ 25 = 60% | [Provisioned pricing](https://aws.amazon.com/dynamodb/pricing/provisioned/) |
| 25 GB storage | B job estimate = 500 × 50 × 1.3 KB = 32.5 MB. All records together target at most 25 × 0.90 = 22.5 GB before ordinary work stops. Actual peak depends on backlog and deletion lag. | B jobs ≈ 0.13%, aggregate cutoff 90% before shared use | [Provisioned pricing](https://aws.amazon.com/dynamodb/pricing/provisioned/) |

Explicitly set provisioned mode. [Capacity is billed by the hour for the capacity configured](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/capacity-mode.html). The default on-demand mode gets only the [storage allowance](https://aws.amazon.com/dynamodb/pricing/provisioned/). Remaining regional headroom before other tables is 25 − 10 = 15 RCU and 25 − 15 = 10 WCU. Two identical stacks would require 2 × 15 = 30 WCU, exceeding 25 by 5 WCU. Keep development offline by default.

**Amazon CloudWatch**

| Allowance | Our worst-case use | Share | Source URL |
|---|---|---|---|
| 5 GB logs including ingestion, archive and Logs Insights scans | Unverified assumption L. T × 400 B = 17.856 MB ingested, 7 × 1,440 × 400 B = 4.032 MB retained at steady volume, zero planned scans. Add measured platform and error logs. | Ingestion 17.856 ÷ 5,000 ≈ 0.357%. Retained footprint 4.032 ÷ 5,000 ≈ 0.081%. Actual combined use unknown. | [CloudWatch pricing](https://aws.amazon.com/cloudwatch/pricing/) |
| 10 metrics, 3 dashboards, 10 alarm metrics | 0 custom metrics, 0 dashboards, 0 alarm metrics | 0 ÷ each allowance = 0% | [CloudWatch pricing](https://aws.amazon.com/cloudwatch/pricing/) |
| 1,000,000 API requests | 0 explicit monitoring calls planned. Include measured chargeable delivery and operator calls Q. | Q ÷ 1,000,000, unknown until measured | [CloudWatch pricing](https://aws.amazon.com/cloudwatch/pricing/) |

**AWS Budgets**

| Allowance | Our worst-case use | Share | Source URL |
|---|---|---|---|
| Monitoring and notifications free, first two action-enabled budgets free | 1 cost + 1 usage = 2 notification-only budgets, 0 actions | No metered monitoring share, 0 ÷ 2 action-enabled budgets = 0% | [Budgets pricing](https://aws.amazon.com/aws-cost-management/aws-budgets/pricing/) |

**AWS Systems Manager Parameter Store**

| Allowance | Our worst-case use | Share | Source URL |
|---|---|---|---|
| Standard parameters and standard-throughput calls at no additional charge | Standard SecureString only. Bound lookups by parameters read per invocation × invocations. Zero advanced parameters or higher-throughput calls. | No numeric free share specified | [Systems Manager pricing](https://aws.amazon.com/systems-manager/pricing/) |

**AWS Free Tier API**

| Allowance | Our worst-case use | Share | Source URL |
|---|---|---|---|
| No charge per call ([AWS announcement, 2023-11-26](https://aws.amazon.com/about-aws/whats-new/2023/11/aws-free-tier-usage-getfreetierusage-api)); call allowance unverified | Refreshes × pages per refresh × attempts per page, bounded by the monitoring reservation. Stop on exhaustion or throttling. | Unknown, Unverified assumption U | [GetFreeTierUsage API](https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_freetier_GetFreeTierUsage.html) |

**IAM and deployment identity**

| Allowance | Our worst-case use | Share | Source URL |
|---|---|---|---|
| IAM and OIDC billing terms unverified | Deployment sessions plus runtime and scheduler role use. No standing deployment keys. | Unknown, Unverified assumption X | No verified price URL in the supplied facts |

**Network transfer**

| Allowance | Our worst-case use | Share | Source URL |
|---|---|---|---|
| Data transfer out unverified | Sum request bytes, Telegram traffic, responses to callers and any other metered outbound traffic. Stop when the configured byte reservation fails. | Unknown, Unverified assumption N | No verified transfer URL in the supplied facts |

## AWS deployment architecture

| Boundary | Configuration |
|---|---|
| Trigger | One EventBridge Scheduler `rate(1 minute)` schedule targets the discovery function. Zero scheduler retries. No public endpoint, recursion or fan-out. |
| Function | Build `cmd/lambda` for arm64 as `bootstrap` in a zip, runtime `provided.al2023`, memory 256 MB, timeout 15 s, usable deadline 15 − 3 = 12 s. Zero asynchronous retries and maximum event age 60 s. |
| Packaging | Check the artifact against [Lambda limits](https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html) of 50 MB zipped and 250 MB unzipped. Keep build artifacts local by default. |
| Data | One regional `jobradar` table with PK and SK. Query `SRC` in pages. Read membership on changed syncs, write job deltas, and use conditional state and transactional quota records. No secondary indexes. |
| Messaging | Poll [Telegram](https://core.telegram.org/bots/api) inside the tick with no webhook. Persist the offset, authenticate the candidate and drain a capped outbox. No separate command function. |
| Operations | Emit one bounded JSON summary per tick to a dedicated log group with seven-day retention. Read only named SSM SecureString parameters created outside Terraform. |
| Optional integration | Keep n8n off the MVP path. An authorized [n8n Lambda node](https://docs.n8n.io/integrations/builtin/app-nodes/n8n-nodes-base.awslambda/) may invoke a separately reviewed admin function through IAM. Charge its usage to the same budget. |

Use three distinct identities. The scheduler role can invoke only its target. The runtime role can access the table, its parameters and log group, call `freetier:GetFreeTierUsage` and update its own schedule for emergency shutdown. Scope any necessary role passing to the scheduler role and service. Deny infrastructure provisioning and self-invocation. The deployment role uses GitHub OIDC restricted to the approved repository and environment. Review its plan separately from runtime access.

## Infrastructure-level cost protection

| Control | Enforcement and fallback |
|---|---|
| Concurrency | Request reserved concurrency 1 only when unreserved concurrency − 100 ≥ 1. [Reservation is free and caps concurrency](https://docs.aws.amazon.com/lambda/latest/dg/configuration-concurrency.html). [New accounts may have lower quotas](https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html). If refused, request a free quota increase and retain the conditional database lease, zero retries and 15 s < 60 s timeout. Losing the lease stops work after entry. |
| Admission | Check pause first and again before each reservation. Atomically claim worst-case resources only if claimed + cost ≤ cutoff in every applicable period. Include outstanding claims, bytes, provider calls, messages and the [fixed tick cost](cost-model.md#fixed-monthly-consumption). Count pre-entry costs even for rejected work. |
| Reconciliation | Commit actuals once per reservation ID. Release only work proven never started. Charge expired open claims in full. Track daily aggregates and monthly totals independently of billing updates. |
| Account view | Page through [GetFreeTierUsage](https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_freetier_GetFreeTierUsage.html) using filters, `maxResults` from 1 to 1,000 and `nextToken`. Match service, operation, region, usage type, unit and offer type. Capture actual, forecast and limit. Keep the last complete snapshot on throttling. |
| Forecast | Effective use = max(local month use, provider actual + local use in the last 24 h). Allow a conservative overlap of one day. Add outstanding reservations for admission. Compare current and projected use (used + recent velocity × time left) with each limit and check provider forecasts. Choose the most restrictive result. |
| Degradation | NORMAL below 50%, OPTIMIZED from 50%, RESTRICTED from 70%, CRITICAL from 80%, PAUSED from 90%. Limit the emergency pool to the band from 90% to 95%. An unreadable ledger pauses ordinary work. Usage older than 36 h forces at least RESTRICTED and older than 72 h forces PAUSED. If no reliable baseline exists, start paused. |
| Storage | No autoscaling, replicas, streams or point-in-time recovery. Filter expired rows at read time and budget them until deletion. Retain expired jobs 90 days, notifications 30 days, events seven days up to 10,000, settled reservations seven days and ledger aggregates 13 months. |
| Alerts | One USD 1 cost budget and one usage budget with email notifications, no actions. Set the usage threshold from the reviewed allowance and cutoff. Verify recipients and delivery before enablement. [Billing lag](https://docs.aws.amazon.com/cost-management/latest/userguide/budgets-best-practices.html) requires independent enforcement. |

**Shutdown and recovery**

1. On manual pause or exhausted ordinary capacity, persist reason, actor and time in `SYS/STATE`. Block ordinary reservations, cancel active requests where possible, suspend delivery and optional workflows and attempt one emergency Telegram notice per transition.
2. While the schedule remains enabled, fund only bounded control polling, state checks and recovery from the emergency allocation. For a hard stop, use the scoped emergency permission to disable the schedule. Verify it is disabled. If that fails, disable it manually and, where available, [set reserved concurrency to zero](https://docs.aws.amazon.com/lambda/latest/dg/configuration-concurrency.html).
3. Inspect shared usage, outstanding reservations, provider freshness and remaining fixed costs. Resolve the cause and restore a readable ledger. Keep paused while uncertain. After a hard stop an operator must restore any throttled concurrency and re-enable the schedule through the CLI or console with discovery still paused.
4. Verify `/health` and `/budget` on a control tick. Require `/resume` for manual pause and recover one level at a time after 30 minutes of validated margin. Confirm one lease holder and check the next ledger entry.

## Terraform module design

Use separate `development` and `production` roots under `infra/terraform/environments` and reusable modules under `infra/terraform/modules`. Development validates offline with fixtures. Production uses a separately approved account and Region selection. Never assume that environment names isolate allowances. Pin provider versions and commit the provider lock file. Output only non-sensitive identifiers and configuration.

| Module | Inputs | Outputs | Resources | Guardrails |
|---|---|---|---|---|
| `lambda` | Package path and digest, runtime role ARN, log group, table name, parameter names, concurrency eligibility | Function ARN and name | Discovery function and async invocation configuration | arm64 zip, 256 MB, 15 s, reserved 1 when allowed, zero retries, age 60 s, no URL or provisioned concurrency |
| `scheduler` | Function ARN, invoke role ARN, schedule name, approved enabled state | Schedule ARN and name | One schedule and target | One minute, zero retries, preserve emergency disablement until reviewed recovery |
| `dynamodb` | Table name, PK, SK, expiry attribute, capacity settings | Table ARN and name | Single table with TTL | Fixed provisioned 10 RCU and 15 WCU, no secondary index, replica, stream, PITR or scaling |
| `iam` | Table, parameter and log ARNs, predetermined function and schedule identifiers | Runtime and scheduler role ARNs | Trust policies, roles and scoped grants | Target-only invocation, own-schedule emergency update, no runtime provisioning |
| `observability` | Function name and retention | Log group name and ARN | Dedicated log group | Seven days, JSON summaries, no custom metrics, dashboards or alarm metrics |
| `budgets` | Reviewed usage dimension, allowance, cutoff, protected email input | Budget names | Cost and usage budgets with email notifications | USD 1 cost threshold, usage threshold = limit × cutoff, zero actions |
| `github-oidc` | Approved issuer, audience, repository, environment and deployment policy | Provider and deployment role ARNs | OIDC provider or existing provider reference, trust and deployment role | Restrict claims and role passing, separate deployment from runtime, no static keys |

Derive function and schedule identifiers from the same reviewed names before creating roles to avoid circular module dependencies. Pass names of external secrets only. Treat state and saved plans as sensitive even when Terraform masks display values.

| State option | Security and collaboration decision | Cost decision |
|---|---|---|
| Local default | Separate protected, encrypted state and backups by environment. Restrict access to the operator and serialize changes. Keep state, backups, plans, credentials and sensitive variables out of version control and CI artifacts. | No hosted state in the baseline. |
| S3 alternative | Require an ADR covering access, encryption, version recovery, locking and shared operator procedures before adoption. | Unverified assumption X. Review storage, requests and transfer first. |
| HCP Terraform alternative | Require an ADR covering workspace access, collaboration, secret handling and recovery. | Unverified assumption X. Verify plan eligibility and cost first. |

Run formatting and validation, then inspect plan JSON with `jq`. Reject unknown or unreviewable cost settings, unauthorized replacements and deletes, and every resource outside the module allowlist. Reject **EKS, NAT gateways, Elastic IPs or other dedicated public IPs, RDS or other managed relational databases, load balancers, provisioned Lambda concurrency, autoscaling and on-demand DynamoDB billing**. Reject extra schedules, tables, indexes, premium options and public endpoints. Compare the plan with payer-wide headroom and current pricing. Require human review of the exact plan before any real apply or destroy. Recheck emergency state before enabling a schedule.

## Remaining billing risks

| Charge path | Guard and residual exposure |
|---|---|
| Paid plan overage, expired credits, account eligibility changes or another workload consuming shared allowances | Verify plan and actual remaining units before deployment and each refresh. Exclude credits from the model. The [Free plan](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier.html) can suspend service. A Paid plan can still bill excess. |
| Invocations before admission, timeouts, duplicate delivery, manual tests, retries, extra schedules, integration calls or a compromised caller | Restrict invocation, use the lease, disable retries, bound duration, count all functions and disable the schedule early. [Lambda](https://aws.amazon.com/lambda/pricing/) and [Scheduler](https://aws.amazon.com/eventbridge/pricing/) counters remain independent. |
| Paused polling, stale telemetry, missing usage dimensions, API throttling or abrupt consumption between refreshes | Reserve monitoring separately, bound API work, stop on unreliable accounting and disable the schedule before emergency capacity runs out. Exclude Cost Explorer. See Unverified assumption U. |
| Excess provisioned hours, parallel environments, tables or indexes, on-demand requests, replicas, backups, streams and recovery features | Sum [provisioned capacity](https://aws.amazon.com/dynamodb/pricing/provisioned/) by payer, Region and hour. Reject unapproved features. Provisioning persists after a pause. |
| Job churn, memberships, duplicate keys, delayed expiry, outbox growth, user history and accumulated ledger records | Track actual total storage, bound retention and suppress new writes before exhaustion. A stopped schedule does not remove stored data. |
| Error loops, platform logs, long retention, scans, dashboards, metrics, alarms or API calls | Bound line sizes, redact payloads and check [CloudWatch usage](https://aws.amazon.com/cloudwatch/pricing/) including operator actions. Measure system logs before relying on L. |
| Larger responses, cross-boundary traffic, outbound messages, package transfers or optional endpoints | Meter directions separately, cap bytes and reject unbudgeted network paths. Verify transfer terms under N. |
| Advanced parameters, elevated throughput, key management or other secret dependencies | Enforce [standard parameters and throughput](https://aws.amazon.com/systems-manager/pricing/). Verify encryption and ancillary charges under X. |
| Budget actions, extra monitoring or delayed alerts | Keep [notification-only budgets](https://aws.amazon.com/aws-cost-management/aws-budgets/pricing/) and use independent cutoffs. An alert cannot reverse a charge. |
| CI runners, artifacts, remote state, optional hosting, paid integrations or new infrastructure from drift or leaked credentials | Keep state and packaging local, audit roles and plans, reject extras and review external billing separately. Only [standard GitHub-hosted runners in public repositories](https://docs.github.com/en/billing/concepts/product-billing/github-actions) are assumed covered when eligible. |

## Open assumptions

| ID | Status | Verification before relying on the estimate |
|---|---|---|
| A | Unverified assumption | The reported legacy account cutoff of 2025-07-15, the target account's offer eligibility, service access and unused shared allowances require account inspection. |
| C | Unverified assumption | The reported initial concurrency of 10 and availability of a free quota increase are unconfirmed. Check unreserved concurrency directly. |
| P | Unverified assumption | Whether x86 and Arm share the Lambda allowance and the applicable GB-second rates require verification. Aggregate both conservatively. |
| I | Unverified assumption | Count secondary-index capacity against the regional allowance until confirmed. The design has none. |
| U | Unverified assumption | GetFreeTierUsage calls are free of charge ([AWS announcement, 2023-11-26](https://aws.amazon.com/about-aws/whats-new/2023/11/aws-free-tier-usage-getfreetierusage-api)). Verify coverage and freshness. Model a delay up to 24 h. Treat Cost Explorer requests as potentially billable and omit them. |
| N | Unverified assumption | The reported 100 GB monthly transfer-out allowance, actual traffic classifications and byte volumes are unverified. Do not rely on that allowance. |
| L | Unverified assumption | JSON logging with system level WARN may suppress START, END and REPORT. Verify the 400-byte summary estimate and all added log and API volume. |
| X | Unverified assumption | Check IAM, OIDC, encryption, local and remote state, artifact storage, runner eligibility and ancillary service costs. The baseline assumes zero additional charges. |
| W | Unverified assumption | Validate the [workload estimates](cost-model.md#open-assumptions), retention lag, item sizes, request counts and remaining account headroom before live use. |
