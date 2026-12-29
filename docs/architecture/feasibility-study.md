# JobRadar42 feasibility study

## Executive summary

JobRadar42 is viable for **one user monitoring 100–500 companies at zero recurring infrastructure cost** under the [capacity assumptions](cost-model.md#open-assumptions). Use a scheduled Go function, a fixed-capacity table and Telegram polling. Keep Docker Compose for offline development. Reduce coverage before risking a charge. Approve the architecture first and require a separate human decision before deployment.

Seven corrections govern that verdict.

1. The [AWS Free plan](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier.html) prevents charges until upgrade but ends within six months or when credits run out. The Paid plan has no hard spending cap.
2. [Reserved concurrency](https://docs.aws.amazon.com/lambda/latest/dg/configuration-concurrency.html) of one may be refused. Keep the database lease, zero scheduler retries and a 15-second timeout below the 60-second interval. Request a free quota increase.
3. Boards share provider hostnames. Our limit of two requests per second per host confines 1–5 minute polling to a small fast tier.
4. Scenario D exceeds always-free capacity. It needs 13,550 requests per hour against a ceiling of 4,320.
5. Keep extracted fields, a hash and at most a 1 KB excerpt. Discard full descriptions.
6. Telegram commands wait for the next healthy tick, up to 60 seconds.
7. [Lever](https://github.com/lever/postings-api/blob/master/README.md) documents no publication time. [Ashby](https://developers.ashbyhq.com/docs/public-job-posting-api) documents no ID. Treat each as unknown unless supplied. Use Ashby's job URL as the fallback key.

## Functional requirements

Priorities incorporate the binding scope decisions. Section numbers refer to the specification.

| ID | Requirement | Priority | Source section |
|---|---|---|---|
| F01 | Let the candidate configure companies and authorized Greenhouse, Lever and Ashby boards by provider and token. | MVP | §2, §42 |
| F02 | Select due boards by tier and lateness, adapt intervals and carry over work that cannot fit. | MVP | §2–3, §26 |
| F03 | Normalize postings, preserve unknowns, persist changes and suppress duplicate alerts across sources. | MVP | §2, §42 |
| F04 | Rank changes against a configurable profile and explain scores, unknowns and hard rejections without AI. | MVP | §2, §5, §42 |
| F05 | Authenticate Telegram users, poll commands, deliver actionable matches and record preferences, feedback and application history. | MVP | §2, §4–5, §41–42 |
| F06 | Reserve worst-case usage atomically, reconcile actuals, forecast period totals and restrict work before exhaustion. | MVP | §23, §25–26 |
| F07 | Support `/health`, `/budget`, `/pause` and `/resume`, a bounded emergency notice and manual recovery after a hard stop. | MVP | §28 |
| F08 | Run the same discovery cycle on AWS and locally with mock providers and mock Telegram. | MVP | §6–7, §41 |
| F09 | Expose versioned events and governed commands for optional n8n workflows. | portfolio | §2, §6, §41 |
| F10 | Package scheduled execution with Helm and exercise recovery on kind. | portfolio | §6–7, §41 |
| F11 | Discover sources automatically, share collection across users and evaluate additional providers and AI scoring. | deferred | §2, §41 |

Priorities record the study's scope. Parts of F11 are built since; see [Mandatory and optional components](#mandatory-and-optional-components).

## Non-functional requirements

| ID | Requirement | Priority | Source section |
|---|---|---|---|
| N01 | Target zero recurring spend. Enforce quota safety and cost predictability before latency, coverage and availability. | MVP | §3–4, §23 |
| N02 | Require no paid proxy, model, subscription, dedicated host or cluster. AWS must run with the candidate's machine off. | MVP | §4–6 |
| N03 | Respect access controls, CAPTCHA, cooldowns and tighter provider restrictions. Never submit an application without human approval. | MVP | §4 |
| N04 | Keep one Go modular monolith with separate entry points, ports and contract-tested adapters. Compose must run without AWS or Kubernetes. | MVP | §5–7 |
| N05 | Meter cloud billing units, service limits, local resources, application work and external API limits separately. Fail closed on unreliable accounting. | MVP | §23, §25–26 |
| N06 | Bound concurrency, retries, execution time, storage and logs outside the application. Forbid automatic scaling and recursive triggers. | MVP | §27–29 |
| N07 | Protect secrets and state, separate identities, pin providers and require plan policy checks and human approval for cloud changes. | MVP | §22, §27 |
| N08 | Run automated tests and validate multi-architecture container artifacts and infrastructure before release. | MVP | §5, §41–42 |
| N09 | Bound pod resources and workflow concurrency, retries and retention. Keep discovery independent of n8n. | portfolio | §6, §27, §42 |
| N10 | Reassess storage, isolation and coverage against measured multi-user demand before scaling. | deferred | §29, §41 |

## Infrastructure alternatives comparison

The machine column identifies what must stay running for unattended discovery. Effort and portability are design assessments. **Unverified assumption** applies to the host costs and operating conditions listed under Open assumptions.

| Alternative | Recurring cost | Hard cost cap | Always-on machine needed | Operational effort | Portability |
|---|---|---|---|---|---|
| AWS serverless | Zero target within [allowances](aws.md#verified-aws-free-tier-analysis) | [Free plan only until it ends](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier.html). None on Paid | No personal host | Review quotas, Terraform plans and billing | Shared core, AWS-specific scheduler and storage |
| Docker Compose on a personal machine | Existing hardware assumed, power and connectivity unverified | No total cost cap assumed | Yes, personal machine | Maintain host, process and SQLite backups | Same image and local database |
| Self-hosted Kubernetes (kind/K3s) | Host and power costs unverified | Resource limits only, no spend cap assumed | Yes, cluster host | Maintain cluster, storage, policies and jobs | Helm on kind, K3s compatibility unverified |
| Fly.io | [About USD 2.34 per month for one small machine and volume, not zero](fly-io-evaluation.md) | None stated on the pricing page | Hosted runtime assumed, no personal host | Verify billing, persistence and scheduling | Container reusable, platform configuration unverified |
| Paid VPS | Pricing unverified | Unknown | Rented host, no personal host assumed | Manage OS, updates, backups and recovery | Reuse Compose and SQLite |

## Recommended MVP architecture

Use AWS for unattended operation and Compose for reproducible offline testing. Both invoke the same application use case, `Tick`. The domain depends only on the Go standard library. The application defines the ports for providers, stores, clock, notification and usage reporting. Infrastructure implements them. The independent governor owns its storage contract in `pkg/resourcegovernor`.

| Runtime | Entry point and sole scheduling authority | Persistence and controls |
|---|---|---|
| AWS production | EventBridge Scheduler invokes `cmd/lambda` once per minute | DynamoDB, AWS usage adapter and local ledger |
| Compose | `cmd/jobradar serve` owns the ticker. Use `tick` for one run, `admin` for operations and `mock` for fixtures | SQLite, local ledger and physical limits |
| Optional kind | CronJob runs `jobradar tick` with `concurrencyPolicy: Forbid` | Persistent volume, namespace quotas and container limits |

The work deadline is 15 − 3 = 12 seconds. Every trigger, including a manual run, goes through the same lease and governor.

The table is the study's plan. The code runs the steps in this order: control, usage (AWS usage provider only) and Telegram, under an emergency reservation and before the lease. It then takes the lease, settles expired reservations, rechecks pause, reserves, and runs discovery, AI (optional), source discovery (optional), notify and heartbeat.

| Order | Tick behavior |
|---|---|
| 1–4 | Check system state, acquire the lease conditionally, settle expired reservations as fully used and reserve the maximum tick cost. Recheck pause before reserving. |
| 5 | Poll [Telegram](https://core.telegram.org/bots/api) with a persisted offset and an allowlist. Polling is the default and requires that no webhook is set; [webhook mode](../runbooks/telegram.md#webhook-mode) is optional. While paused, allow only bounded recovery controls and emergency accounting. |
| 6 | Query the source partition. Prefer high, medium, normal and low tiers in that order, then the most overdue boards. Base intervals are 5, 20, 60 and 240 minutes. |
| 7–8 | Normalize changes, deduplicate by source ID and external ID, canonical URL, company/title/location and hash. Flag fuzzy matches for review. Persist deltas and score new or changed jobs. |
| 9–11 | Drain the bounded notification outbox, commit measured usage, recompute mode and release the lease. Enabled integration events are appended earlier, during discovery. |

Construct HTTPS requests from an allowlisted provider and a validated board token. Use [Greenhouse](https://docs.greenhouse.io/job-board.html) list content, [Lever](https://github.com/lever/postings-api/blob/master/README.md) pagination capped locally at ten pages and [Ashby](https://developers.ashbyhq.com/docs/public-job-posting-api) board data. Block private, loopback and link-local destinations at dial time. Limit each request to 10 seconds, 8 MB, three same-host redirects and two retries within the deadline. Respect `Retry-After`, use supplied cache validators and fall back to body hashes. Open a source breaker after five consecutive failures.

For dimension scores in [0, 1], compute points as 30 × skills + 25 × seniority + 20 × geography + 15 × experience + 10 × languages. Score unknowns at 0.5. Reject only confirmed conflicts on hard constraints. Keep the first sync silent. At 60 points or more, enqueue an eligible match once. Pace delivery at one message per chat per second within the tick budget, following [Telegram guidance](https://core.telegram.org/bots/faq). Apply opens a link for the candidate.

Use the higher of current and forecast utilization. At 50% double normal and low intervals, at 70% skip low and optional work, at 80% fetch only high, and at 90% pause ordinary work. Only emergency work may use the band from 90% to 95%. Preserve the reason, actor, time and state, cancel outstanding requests where possible and suspend ordinary notifications and integrations. Attempt one emergency notice per transition. Recover one level at a time after 30 minutes of validated margin. Manual pause requires `/resume`. A disabled AWS schedule requires [manual restart](aws.md#infrastructure-level-cost-protection).

## Mandatory and optional components

| Scope | Components |
|---|---|
| Mandatory MVP | Go core with JSON configuration, resource governor, scheduler, kill switch, SQLite and DynamoDB adapters, three board adapters, deterministic matching, AI port with no-op adapter, Telegram polling, outbox, application tracking, Compose with mocks, Terraform and AWS serverless deployment |
| Optional portfolio after MVP | n8n Community Edition workflows and private integration, Helm on kind with resource limits and recovery tests |
| Deferred and still not built | Arbitrary URLs, SmartRecruiters, Workday, Redis and Fly.io |
| Deferred at study time, since built | [Source discovery](source-discovery.md), [RSS](../providers/rss.md), [multi-user operation](multi-user.md), [AI inference with Ollama](ai-stage.md), [PostgreSQL](../runbooks/local.md), [Telegram webhooks](../runbooks/telegram.md#webhook-mode) and [Prometheus metrics](metrics.md). All are optional |

## Implementation roadmap

Advance only after validating the preceding phase. The portfolio phases add no dependencies to the MVP.

| Phase | Deliverable and exit evidence |
|---|---|
| 0 | Review feasibility, [AWS allowances](aws.md), provider access, [n8n licensing](https://github.com/n8n-io/n8n/blob/master/LICENSE.md), alternatives, cost risks and governance. Obtain architecture approval. |
| 1 | Establish Go entities, ports, scheduler, governor, kill switch and test harness. Exercise reservation races and recovery. |
| 2 | Build multi-stage images and Compose with SQLite and mock services. Pass offline integration tests. |
| 3 | Verify all three provider fixtures, normalization, deduplication, scoring and adaptive scheduling. |
| 4 | Verify Telegram authorization, delivery, commands, preferences, application states and budget reports. |
| 5a | Offline AWS adapters, Lambda package, Terraform modules, Terraform validate, plan JSON policy checks and cost simulations. Test with fixtures and no live account. |
| 5b | With human approval, check real AWS quotas and shared usage, review the actual plan, deploy the approved changes and verify runtime, monitoring and shutdown. |
| 6 | Test versioned events, acknowledgements, reusable n8n workflows and the optional Compose profile with n8n online and offline. |
| 7 | Install Helm on kind and verify resource enforcement, scheduling, persistence and failure recovery. |
| 8 | Recalculate capacity before adding discovery, shared multi-user collection, advanced matching, optional AI or other deployment targets. |

## Acceptance criteria

**MVP**

- M01. A clean Compose start completes a mock discovery cycle and preserves application state across restart without AWS credentials.
- M02. After approval, Terraform reproduces the reviewed resources and a second unchanged plan reports zero changes.
- M03. The AWS schedule completes consecutive ticks with the local host, Kubernetes, n8n and AI unavailable.
- M04. Fixtures for 100 and 500 companies exercise all three providers with zero alerts on baseline and one alert per distinct eligible new job on replay.
- M05. Profile fixtures confirm the 60-point boundary, unknown scores of 0.5 and rejection of confirmed hard conflicts.
- M06. An authorized command is processed by the next healthy tick within 60 seconds, an unauthorized command changes no state and an application update survives restart.
- M07. Concurrent attempts cannot claim more than the cutoff. Repeating a reservation ID leaves totals unchanged and an expired open claim counts in full.
- M08. Utilization fixtures at 50%, 70%, 80% and 90% select the four successive restrictions. An unreadable ledger permits zero ordinary fetches.
- M09. A pause preserves state and attempts one emergency notice. Validated manual recovery restores scheduling without replaying delivered alerts.
- M10. The race-enabled gate and adapter contracts pass, forbidden plans fail policy checks and every remaining billing risk has a documented guard.

**Extended platform**

- E01. The same fixture produces identical job IDs, scores and application states under Compose, the Lambda adapter and kind.
- E02. An n8n workflow consumes and acknowledges an event. Replaying its command causes no duplicate change and disconnecting n8n leaves discovery operational.
- E03. A kind test rejects an over-quota workload, prevents overlapping CronJobs and preserves state across pod replacement.
- E04. CI validates Terraform, policy fixtures, container builds and scans, Helm lint and a local cluster smoke test before deployment approval.

## Risks, limitations and assumptions

| Risk | Decision |
|---|---|
| Shared AWS usage or delayed billing | Reconcile account and local usage, degrade early and retain [independent controls](aws.md#remaining-billing-risks). |
| Polling contention or outages | Defer lower tiers and report overdue boards. Never infer publication time from first observation. |
| Loss of a command during shutdown | Inspect offsets and state after recovery. [Telegram keeps updates for at most 24 hours](https://core.telegram.org/bots/api). |
| Incomplete descriptions or uncertain duplicates | Expose missing evidence and flag fuzzy matches. Keep the application decision with the candidate. |
| Growth beyond one user | [Multi-user operation](multi-user.md) is built. Treat C and D as [capacity studies](cost-model.md#scenario-c) and validate fan-out, privacy and budgets before running them. |

**Open assumptions**

| Status | What must be verified |
|---|---|
| Unverified assumption | The tier mixes, board sizes, change rates, host balance, 150 KB average response, 400 ms latency and notification load in the [cost model](cost-model.md#open-assumptions) represent the candidate's workload. |
| Unverified assumption | Real GET limits and ETag or Last-Modified support for all three providers, Lever `createdAt` and Ashby `id` require observation. The host cap is our policy. |
| Unverified assumption | Account eligibility, unused allowances, new-account concurrency and quota increases, usage API charges and lag, transfer, platform logs and ancillary costs require [AWS checks](aws.md#open-assumptions). |
| Unverified assumption | Personal host availability and incremental costs, K3s compatibility, Fly.io and VPS pricing, spending controls, operating effort and hosting conditions require local or vendor checks. |
| Unverified assumption | Enforcement of NetworkPolicy by the default [kind CNI](https://kind.sigs.k8s.io/docs/user/configuration/) needs an isolation test before relying on it. |

## Document map

The map assigns each §43 item to its review location, including planned companion documents.

| §43 | File | Heading |
|---|---|---|
| 1 | `feasibility-study.md` | Executive summary |
| 2 | `feasibility-study.md` | Functional requirements |
| 3 | `feasibility-study.md` | Non-functional requirements |
| 4 | `aws.md` | Verified AWS free-tier analysis |
| 5 | `n8n.md` | Verified n8n licensing and infrastructure analysis |
| 6 | `../providers/README.md` | Verified recruitment provider analysis |
| 7 | `feasibility-study.md` | Infrastructure alternatives comparison |
| 8 | `feasibility-study.md` | Recommended MVP architecture |
| 9 | `aws.md` | AWS deployment architecture |
| 10 | `runtime-environments.md` | Docker Compose architecture |
| 11 | `runtime-environments.md` | Kubernetes architecture |
| 12 | `n8n.md` | n8n integration architecture |
| 13 | `diagrams.md` | Mermaid system diagrams |
| 14 | `domain-and-data.md` | Domain model |
| 15 | `domain-and-data.md` | Database schema and access patterns |
| 16 | `../providers/README.md` | Provider adapter contracts |
| 17 | `algorithms.md` | Adaptive scheduling algorithm |
| 18 | `algorithms.md` | Deduplication algorithm |
| 19 | `algorithms.md` | Matching algorithm |
| 20 | `n8n.md` | Automation event contracts |
| 21 | `algorithms.md` | Resource governor algorithm |
| 22 | `algorithms.md` | Emergency shutdown architecture |
| 23 | `cost-model.md` | [Method and inputs](cost-model.md#method-and-inputs) (Normal and worst-case cost calculations) |
| 24 | `aws.md` | Terraform module design |
| 25 | `../security/threat-model.md` | Security threat model |
| 26 | `failure-scenarios.md` | Failure scenarios |
| 27 | `../adr/README.md` | Architecture Decision Records |
| 28 | `engineering.md` | Repository structure |
| 29 | `engineering.md` | Testing strategy |
| 30 | `engineering.md` | CI/CD pipeline |
| 31 | `feasibility-study.md` | Implementation roadmap |
| 32 | `feasibility-study.md` | Acceptance criteria |
| 33 | `feasibility-study.md` | Risks, limitations and assumptions |
