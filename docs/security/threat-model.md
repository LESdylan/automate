# Security threat model

## Security threat model

Scope: the JobRadar42 backend in its three deployments (AWS serverless, Docker Compose, Kubernetes), the Telegram interface, the optional n8n consumer, and the delivery pipeline that produces the artifacts. The candidate is the only intended user in the MVP.

Method: enumerate assets, place trust boundaries, then list threats with the control that stops each one, the place in the codebase or infrastructure where the control lives, and the test that proves it. A control without a test is a claim, not a control.

Standing premises:

| Premise | Basis |
|---|---|
| Job descriptions, provider responses and n8n payloads are untrusted data, never instructions | Binding matching rule |
| Resource safety outranks availability; when quota information is unreliable the system stays paused | Binding governor rule |
| The repository is treated as public, where standard GitHub-hosted runners are free | https://docs.github.com/en/billing/concepts/product-billing/github-actions |
| No public HTTP ingress exists in the AWS profile; a Lambda has no persistent HTTP endpoint | Binding AWS deployment decision |
| Secrets are created outside Terraform and stored as SSM Parameter Store SecureString; standard parameters have "No additional charge" | https://aws.amazon.com/systems-manager/pricing/ |

## Assets and trust boundaries

| Asset | Impact if compromised | Where it lives |
|---|---|---|
| Telegram bot token | Full control of the bot, message history, impersonation of the candidate's assistant | SSM SecureString, injected at runtime |
| AWS deployment identity | Infrastructure creation, spend, data destruction | GitHub OIDC, short-lived, deployment role only |
| AWS runtime identity | Read and write of the single table, log writes, self-schedule disable | Lambda execution role |
| Candidate profile, preferences, company list | Personal data disclosure | `USER#<userID>` items `PROFILE`, `PREFS` |
| Application history and feedback | Personal data disclosure, inference about the candidate's job search | `USER#<userID>` items `APP#`, `FB#` |
| Telegram chat and user identifiers | Personal data disclosure, targeted messaging | Configuration and SSM, never in logs |
| n8n credential encryption key and stored credentials | Mailbox, spreadsheet and API access | n8n persistent volume |
| Admin API bearer token | Forged ingestion, forced ticks, quota consumption | SSM SecureString or Kubernetes Secret |
| Terraform state | Reveals every value Terraform ever managed, including sensitive variables | Local file, excluded from version control |
| Quota ledger and reservations | Forgery causes overspend or a permanent false pause | `QUOTA`, `RSV`, `LEDGER#` items |
| Job corpus and match results | Integrity loss, notification spam, poisoned matching | `JOB#`, `SRC#`, `MATCH#` items |
| Build and release artifacts | Supply-chain compromise of every deployment | GitHub Actions, Lambda zip, container image |

Trust boundaries, ordered from least to most trusted:

| Boundary | Crossing | What is enforced at the crossing |
|---|---|---|
| B1 | Public ATS hosts to fetch engine | https only, per-provider host allowlist, dial-time address filter, redirect cap, body cap, timeout, per-host rate limit |
| B2 | Telegram Bot API to tick | Allowlisted user and chat identifiers, persisted offset, no webhook while polling |
| B3 | n8n to admin API | Bearer token on a private network, or IAM invocation in AWS mode; schema validation; governor reservation |
| B4 | Application to storage adapters | Parameterized statements or condition expressions, deterministic identifiers, conditional writes |
| B5 | Runtime identity to AWS control plane | Least-privilege runtime role that cannot provision infrastructure |
| B6 | Pipeline to cloud account | OIDC-assumed deployment role, environment protection, human approval |
| B7 | Container to host | Non-root, read-only root filesystem, dropped capabilities, no host mounts, resource limits |
| B8 | Repository to the public | No secrets, no state, no personal data, secret-pattern policy test |

## Threats and controls

| Threat | Vector | Control | Where enforced | Test |
|---|---|---|---|---|
| SSRF and redirects | A crafted board token, or a provider response redirecting to `127.0.0.1`, `169.254.169.254` or an RFC 1918 address | A source is `(provider, board token)` with token pattern `^[A-Za-z0-9_-]{1,64}$`; the adapter builds the URL; https only; per-provider host allowlist; dial-time rejection of private, loopback and link-local addresses; at most 3 same-host redirects and no cross-host redirect; 10 s request timeout | `internal/domain/source`, `internal/infrastructure/providers`, `internal/infrastructure/httpfetch` | Unit tests over a table of hostile URLs and redirect chains with an injected dialer; integration scenario "Malicious source URLs" |
| Oversized responses | A board returns a multi-gigabyte body, or a compressed body that expands, exhausting memory or the 15 s tick | 8 MB body cap enforced while streaming, `Content-Length` pre-check, decode abort on cap, one shared client, global concurrency 8 | `internal/infrastructure/httpfetch` | Unit test streaming past the cap; integration scenario "Oversized HTTP responses"; the Lambda zip limit of 50 MB zipped and 250 MB unzipped is checked at packaging (https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html) |
| Malicious job text and prompt injection | A posting contains "ignore previous instructions", a fake command, markup or a payload aimed at the optional AI stage | Job text is data: it is never passed to a shell, a template engine, a query string or an instruction channel; HTML is reduced to text; at most a 1 KB excerpt plus a content hash and extracted fields are stored; the [AI stage](../architecture/ai-stage.md) is off by default; Telegram rendering escapes content | `internal/domain/job`, `internal/application/matching`, `internal/infrastructure/telegram` | Unit corpus of injection strings asserting no state change and no command interpretation; matching tests assert text never reaches an instruction path |
| Telegram user spoofing and replayed updates | A stranger messages the bot, or an attacker replays captured updates to trigger commands or duplicate notifications | Allowlisted user identifiers only, all others ignored without a reply; offset persisted in `SYS/TG#OFFSET`; an update is confirmed only by calling `getUpdates` with an `offset` higher than its `update_id`; `limit` within 1-100; updates are kept at most 24 hours; polling and webhook are never enabled together, since `getUpdates` "will not work if an outgoing webhook is set up" (https://core.telegram.org/bots/api) | `internal/infrastructure/telegram`, `internal/application/tick` | Telegram tests with a mocked endpoint returning foreign identifiers, repeated `update_id` values and out-of-order offsets |
| Leaked bot token | Token committed, printed in a log, baked into an image, or read by another workload | Token only in SSM SecureString created outside Terraform; runtime role reads only its own parameters; redaction in the log encoder; no secret in the image or the workflow JSON; rotation runbook | `infra/terraform/modules/iam`, `internal/infrastructure/config`, `docs/runbooks/` | Policy test scanning tracked files for secret patterns; unit test asserting the log field set contains no credential material |
| Leaked AWS credentials | Long-lived access keys in the repository, in CI variables or in a developer profile | No IAM user access keys are created; GitHub OIDC issues short-lived deployment credentials; runtime and deployment roles are separate; the runtime role cannot provision infrastructure; blast radius is bounded by reserved concurrency and the self-schedule disable | `infra/terraform/modules/iam`, `.github/workflows/` | Infrastructure policy tests over the plan JSON reject access-key resources and assert role separation; CI runs with `persist-credentials: false` |
| Secrets in Terraform state | A sensitive variable value is written to state, and the state is committed, uploaded as an artifact or shared | Secrets are created outside Terraform, so they never enter state; marking a variable sensitive does not remove it from state, so the project does not rely on that; state is local by default, excluded from version control, never uploaded as an artifact | `infra/terraform/`, `.gitignore`, ADR 0008 | Policy test asserting the ignore rules cover state and backup files and that no state file is tracked; CI check on the artifact file list |
| n8n editor exposure | The editor port is published on `0.0.0.0`, or a LoadBalancer or ingress is added, exposing an unauthenticated automation console | Editor bound to `127.0.0.1` in Compose; ClusterIP plus port-forward in Kubernetes; no LoadBalancer, no managed ingress; one replica; credentials encrypted in the persistent volume; workflows inactive until approved | `compose.yaml`, `infra/kubernetes/helm/` | Docker integration test asserting the published bind address; Helm template policy test rejecting `Service` of type `LoadBalancer` and any ingress |
| Quota bypass through n8n | A workflow writes to storage directly, calls a command in a loop, or requests ticks faster than the scheduler | n8n has no database credentials; every inbound command reserves before acting; `run` goes through the same scheduler lease and the same worst-case reservation; a refusal is final for that run; the governor cutoff is 90% of the limit with an emergency pool to 95% | `internal/application/integration`, `internal/infrastructure/adminapi`, `pkg/resourcegovernor` | Contract tests asserting rejection without a reservation; governor tests for concurrent reservations and cutoff enforcement; scenario "Invalid n8n workflow requests" |
| Dependency and image supply chain | A compromised module, tool download, base image or GitHub action executes in CI or in the runtime | Dependency set limited to `aws-sdk-go-v2`, `aws-lambda-go`, `modernc.org/sqlite` and `pgx` with a committed `go.sum`; tool archives verified by SHA-256 in `scripts/bootstrap-tools.sh`; actions pinned by full commit SHA; multi-stage build with a digest-pinned minimal base; image vulnerability scan before packaging | `go.mod`, `go.sum`, `scripts/bootstrap-tools.sh`, `Dockerfile`, `.github/workflows/` | Dependency audit stage; container scanning stage; the bootstrap script fails closed on a checksum mismatch |
| Denial of wallet through invocation abuse | A public endpoint, a recursive invocation, unbounded async retries or a fan-out multiplies billed requests | No public endpoint; EventBridge Scheduler `rate(1 minute)` with 0 retry attempts; async retries 0 and event age 60 s; reserved concurrency 1 where the account quota allows, otherwise a database lease; timeout 15 s shorter than the interval; no recursion; governor cutoff; one cost budget at USD 1 with email alerts and no actions; the function can disable its own schedule | `infra/terraform/modules/lambda`, `infra/terraform/modules/scheduler`, `infra/terraform/modules/budgets`, `pkg/resourcegovernor` | Policy tests over the plan JSON assert retry, concurrency, timeout and billing-mode values; scenarios "Duplicate scheduler invocations" and "Free-tier quota exhaustion"; billing data is updated at least once per day, so alerts are not treated as instantaneous (https://docs.aws.amazon.com/cost-management/latest/userguide/budgets-best-practices.html) |
| Container escape surface | A privileged container, a host mount, a writable root filesystem or a root process turns a parsing bug into host access | Non-root user, read-only root filesystem, all capabilities dropped, no privilege escalation, no hostPath, no container runtime socket, explicit CPU and memory limits, one replica; the AWS profile uses a zip artifact and runs no container at all | `Dockerfile`, `compose.yaml`, `infra/kubernetes/helm/` | Docker integration test asserting the effective user and read-only root; Helm policy test rejecting privileged, hostPath and hostNetwork |
| Public repository leaks | A secret, a state file, a chat identifier or candidate personal data is committed to a public repository | Ignore rules for state, credentials and local configuration; policy tests scan tracked files; documentation refers to "the candidate" and carries no personal data; exported workflow JSON references credentials by name only; commit-trailer check already runs in CI | `.gitignore`, `scripts/`, `tests/policy/`, `.github/workflows/ci.yml` | Policy tests over the tracked file list; the existing trailer check runs on pull requests |
| Unauthenticated admin API | The private API is reached from another container or namespace, or the bearer token is guessed | Bearer token compared in constant time; private network binding; per-command authorization; schema validation before any effect; no CORS; Kubernetes NetworkPolicy restricting ingress to pods labelled `jobradar42/access=allowed` | `internal/infrastructure/adminapi`, `infra/kubernetes/helm/` | Contract tests for missing, malformed and wrong tokens; NetworkPolicy enforcement test, which needs a compatible CNI because kind ships kindnetd by default (https://kind.sigs.k8s.io/docs/user/configuration/) |
| Prohibited infrastructure drift | A plan introduces EKS, a NAT gateway, an Elastic IP, RDS, a load balancer, provisioned concurrency, autoscaling or on-demand billing | `jq` policy checks over `terraform show -json` reject every resource outside the approved list; fixed provisioned capacity of 10 RCU and 15 WCU with no autoscaling; plan review before apply | `infra/terraform/`, `scripts/`, CI stage 10 | Infrastructure policy tests with fixture plans, one accepted and one rejected per rule |
| Private CV data sent to an external service | An enrichment workflow attaches profile or CV content to a third-party inference request | Both AI paths are opt-in. The n8n enrichment workflow sends no profile field. The in-tick [AI stage](../architecture/ai-stage.md), off by default, sends skills, seniority, languages and remote preference to a loopback or private endpoint unless `ai.allow_remote` is set | `internal/application/matching`, `internal/application/integration`, `api/schemas/` | Contract test asserting the enrichment schema contains no profile field |
| Secret or bulk data in logs | A debug line dumps a token, a chat identifier or a full description | One JSON summary line per tick of about 400 bytes with a fixed field set; no bodies, no credentials, no chat identifiers; log group retention 7 days; no custom metrics | `internal/application/tick`, `infra/terraform/modules/observability` | Unit test asserting the exact log field set; log volume checked against the 5 GB CloudWatch free allowance (https://aws.amazon.com/cloudwatch/pricing/) |
| Database throttling used as a denial of service | A burst of writes exhausts 15 WCU and starves the governor itself | Fixed provisioned capacity, per-job writes only on change, governance writes of about 8 WCU per tick accounted first, reservations refused before the cutoff, exponential backoff with full jitter on throttling | `internal/infrastructure/dynamodb`, `pkg/resourcegovernor` | Database adapter tests with injected throttling; scenario "Database throttling" |

## Privacy

Data minimisation, retention and purpose:

| Data | Collected | Purpose | Retention |
|---|---|---|---|
| Job posting content | At most a 1 KB excerpt, a content hash and extracted fields; never the full description | Matching and deduplication | Expired jobs 90 days by TTL |
| Candidate profile and preferences | Skills, seniority, geography, languages, company list, given as configuration | Matching | Until deletion is requested |
| Application history and feedback | State transitions and timestamps kept inside the item | Tracking and follow-up | Until deletion is requested |
| Telegram user and chat identifiers | Allowlist and delivery target | Authentication and notification | Configuration lifetime |
| Notification outbox | Rendered message and target | Delivery | 30 days by TTL, deleted on delivery |
| Integration events | Extracted fields, no full text | Optional n8n consumption | 7 days by TTL, cap 10,000 |
| Reservations | Cost and status | Crash-safe accounting | 7 days after settlement |
| Usage ledger | Daily aggregates | Governance and reporting | 13 months |
| Logs | One summary line per tick, no personal data | Operation | 7 days |

TTL deletion is not immediate, so every reader filters by time as well. A record that is logically expired is never returned while it waits for physical deletion.

Deletion: `cmd/jobradar admin` exposes an erase operation for a user. It removes `USER#<userID>` items `META`, `PROFILE`, `PREFS`, every `MATCH#`, `APP#` and `FB#` item, the user's outbox entries and the user-scoped integration events, then records the deletion. Global job corpus items are not personal data and are retained under their own TTL.

Third-party sharing:

| Recipient | What is sent | Condition |
|---|---|---|
| Greenhouse, Lever, Ashby | HTTPS GET for a board token; no candidate data | Always, within the per-host rate limit of 2 requests/s and burst 4 |
| Telegram Bot API | Rendered notification and command replies | Allowlisted chat only, at most 1 message per second per chat |
| n8n | Integration events over a private network | Optional; disabled by default |
| External spreadsheet or mailbox in a workflow | Application rows or job alerts | Only with the candidate's explicit credential configuration |
| AI inference endpoint | The fields listed in the [AI stage](../architecture/ai-stage.md) | Off by default; loopback or private unless `ai.allow_remote`; never CV content |
| Any other service | Nothing | No analytics, no telemetry, no hosted observability in the zero-cost profile |

No automatic application is ever submitted and no recruiter is ever contacted by the system. Apply buttons open the employer's URL and the candidate acts.

## Residual risks

| Risk | Why it remains | Mitigation and monitoring |
|---|---|---|
| Spend is not capped at zero | A Paid plan has no hard cap; a Free plan is charge-proof but lasts "up to six months" (https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier.html) | Governor cutoff at 90%, emergency pool to 95%, USD 1 cost budget with email alerts, kill switch; the study states this plainly instead of promising zero |
| Billing and usage data is late | The provider reading can omit recent usage. The default 24 h provider lag is an Unverified assumption. | Round `min(now − 24 h, sampled at − provider lag)` down to the UTC hour. Use `effective = max(local used this month, provider actual + local usage since window start)`. Require at least RESTRICTED beyond 36 h and PAUSED beyond 72 h. The default overlap at the hard age is `72 h + 24 h = 96 h` plus rounding. |
| Reserved concurrency 1 may be refused | "New AWS accounts have reduced concurrency and memory quotas" (https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html) | Database lease fallback, no scheduler retries, timeout shorter than the interval, free quota request |
| Local Terraform state is a single unencrypted file | Remote state adds a service and a cost decision | File permissions, ignore rules, no artifact upload, ADR 0008 documents the S3 and HCP Terraform options and their trade-offs |
| A leaked bot token is usable until rotated | Telegram bots authenticate by token alone | Allowlist limits what an attacker can trigger, rotation runbook, no token in the repository |
| TTL deletion lag | DynamoDB TTL is asynchronous | Time filters on every read; deletion requests are explicit writes, not TTL |
| Provider rate limits are unknown | Greenhouse states only that "Requests may be rate limited for security and traffic reasons"; Lever documents only 2 application POSTs per second; Ashby documents no limit | Self-imposed 2 requests/s per host, burst 4, circuit breaker after 5 consecutive failures, `Retry-After` honoured as a host cooldown |
| NetworkPolicy may not be enforced by the local CNI | kind ships kindnetd; enforcement by it is unverified | Test with `disableDefaultCNI: true` and a policy-capable CNI before relying on B3 in Kubernetes |
| Users share one deployment | Jobs are shared between users, and one process holds every profile | [Multi-user isolation and its tests](../architecture/multi-user.md#isolation); commands are limited by role |
| Publication time is often unknown | Lever documents no timestamp; Greenhouse `first_published` appears only on single-job retrieval | `published_at` stays null and is reported as unknown; discovery latency is measured from discovery, and publication delay is reported separately |

**Open assumptions**

| Assumption | Status |
|---|---|
| The repository is public; if it is made private, runner billing and the leak blast radius both change | Unverified assumption |
| NetworkPolicy enforcement by kind's default CNI | Unverified assumption (facts.md item 9) |
| Real rate limits, ETag and Last-Modified support of Greenhouse, Lever and Ashby | Unverified assumption (facts.md item 7) |
| How fresh `GetFreeTierUsage` data is (assumed up to 24 h late); calls are free of charge ([AWS announcement, 2023-11-26](https://aws.amazon.com/about-aws/whats-new/2023/11/aws-free-tier-usage-getfreetierusage-api)) | Unverified assumption (facts.md item 4) |
| The concurrency limit of a brand-new AWS account (reported as 10 by third-party sources) | Unverified assumption (facts.md item 11) |
| Lambda JSON logging with system log level WARN suppresses platform START/END/REPORT lines | Unverified assumption (facts.md item 6); the tick emits its own duration field and does not depend on platform lines |
| The cutoff date between legacy and credit-based AWS accounts (reported as 2025-07-15 by third-party sources only) | Unverified assumption (facts.md item 1) |
| The 100 GB monthly data-transfer-out allowance | Unverified assumption (facts.md item 5) |
| Average job-board response size (assumed 150 KB) and fetch latency (assumed 400 ms) | Unverified assumption (facts.md item 10) |
| n8n resource limits, execution-retention settings and editor-binding settings names | Unverified assumption; the binding requirements are fixed, the configuration spelling is not verified |
