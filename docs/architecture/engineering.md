# Engineering

## Repository structure

The tree and the table below are the plan made before the code. The code differs: for example
`internal/application/` also holds `bot`, `control`, `discovery`, `enrichment` and `sourcediscovery`,
and there is no `infra/docker/`. Read the repository for the current layout.

Refined from specification section 38 for two binaries. The four entry points proposed there (`server`, `worker`, `cli`, `lambda`) collapse into `cmd/jobradar` with subcommands and `cmd/lambda`, because there is one use case and one accounting path.

```text
jobradar42/
├── cmd/
│   ├── jobradar/
│   └── lambda/
├── internal/
│   ├── domain/
│   │   ├── job/
│   │   ├── source/
│   │   ├── candidate/
│   │   ├── application/
│   │   ├── match/
│   │   └── event/
│   ├── application/
│   │   ├── ports/
│   │   ├── tick/
│   │   ├── scheduling/
│   │   ├── matching/
│   │   ├── notify/
│   │   └── integration/
│   └── infrastructure/
│       ├── httpfetch/
│       ├── providers/
│       ├── dynamodb/
│       ├── sqlite/
│       ├── telegram/
│       ├── awsusage/
│       ├── adminapi/
│       └── config/
├── pkg/
│   └── resourcegovernor/
├── api/
│   ├── openapi.yaml
│   └── schemas/
├── automation/
│   └── n8n/
│       ├── workflows/
│       └── README.md
├── infra/
│   ├── terraform/
│   │   ├── modules/
│   │   │   ├── lambda/
│   │   │   ├── scheduler/
│   │   │   ├── dynamodb/
│   │   │   ├── iam/
│   │   │   ├── observability/
│   │   │   ├── budgets/
│   │   │   └── oidc/
│   │   └── environments/
│   ├── docker/
│   └── kubernetes/
│       └── helm/
├── configs/
├── tests/
│   ├── contracts/
│   ├── integration/
│   ├── e2e/
│   ├── fixtures/
│   └── policy/
├── docs/
│   ├── architecture/
│   ├── adr/
│   ├── security/
│   └── runbooks/
├── scripts/
├── .github/
│   └── workflows/
├── Dockerfile
├── compose.yaml
├── go.mod
├── Makefile
└── README.md
```

| Directory | Responsibility |
|---|---|
| `cmd/` | Entry points only; no business rules |
| `cmd/jobradar/` | Subcommands `serve`, `tick`, `admin`, `mock`; wires adapters and starts the ticker |
| `cmd/lambda/` | Lambda handler; translates the invocation into one `Tick` call |
| `internal/` | Code that is not a public library |
| `internal/domain/` | Pure rules; standard library imports only |
| `internal/domain/job/` | Canonical job, deterministic identifiers, content hash, excerpt, the five-stage deduplication ladder |
| `internal/domain/source/` | Provider and token pair, token pattern, tiers, source states, backoff arithmetic |
| `internal/domain/candidate/` | Profile, preferences, company list, hard and soft dimension configuration |
| `internal/domain/application/` | Application states and legal transitions, feedback |
| `internal/domain/match/` | Dimensions, verdicts, weights, scoring, explanation content |
| `internal/domain/event/` | Integration envelope and payload types |
| `internal/application/` | Use cases; imports domain and `pkg/` only |
| `internal/application/ports/` | Every port interface the infrastructure must implement |
| `internal/application/tick/` | The single bounded `Tick` use case: lease, reservation, steps and commit |
| `internal/application/scheduling/` | Due selection, tier recomputation, interval and jitter, per-host budget |
| `internal/application/matching/` | Match orchestration over the domain rules; the optional [AI stage](ai-stage.md) is separate |
| `internal/application/notify/` | Outbox drain, per-chat rate limit, message rendering, Telegram command handling |
| `internal/application/integration/` | Event append, consumer cursors, the four inbound commands |
| `internal/infrastructure/` | Port implementations; never imported by domain or application |
| `internal/infrastructure/httpfetch/` | Shared client, SSRF guards, redirect and body caps, retries, breaker, token bucket |
| `internal/infrastructure/providers/` | Greenhouse, Lever, Ashby and RSS adapters and normalization |
| `internal/infrastructure/dynamodb/` | Single-table adapter and the governor `Store` implementation |
| `internal/infrastructure/sqlstore/` | The SQL adapter and governor `Store` implementation, written once; each database supplies a `Dialect` |
| `internal/infrastructure/sqlite/` | Opens SQLite, its schema and migrations, and its `Dialect` |
| `internal/infrastructure/postgres/` | Opens PostgreSQL, its schema and migrations, its retry rule and its `Dialect` |
| `internal/infrastructure/telegram/` | `getUpdates`, `sendMessage`, offset handling, mocked endpoint for tests |
| `internal/infrastructure/awsusage/` | `GetFreeTierUsage` adapter for the `UsageProvider` port |
| `internal/infrastructure/adminapi/` | Private authenticated API for n8n and administration |
| `internal/infrastructure/config/` | JSON configuration loading, lexicons, secret references |
| `pkg/` | Reusable libraries that never import `internal/` |
| `pkg/resourcegovernor/` | Resources, reservations, commit and release, modes, its own `Store` port |
| `api/` | Machine-readable contracts |
| `api/schemas/` | JSON Schema per event type and per inbound command |
| `automation/` | Optional automation assets |
| `automation/n8n/` | Workflow documentation and credential setup instructions |
| `automation/n8n/workflows/` | The seven exported workflow definitions, inactive, without credential values |
| `infra/` | Deployment definitions |
| `infra/terraform/` | Provider pinning, lock file, environment configurations |
| `infra/terraform/modules/` | Reusable modules |
| `infra/terraform/modules/lambda/` | Function, zip artifact, concurrency, timeout, async settings |
| `infra/terraform/modules/scheduler/` | `rate(1 minute)` schedule and its zero-retry policy |
| `infra/terraform/modules/dynamodb/` | Single table, fixed capacity, TTL |
| `infra/terraform/modules/iam/` | Runtime role, deployment role, emergency schedule-control permission |
| `infra/terraform/modules/observability/` | Log group and 7-day retention |
| `infra/terraform/modules/budgets/` | One cost budget at USD 1 and one usage budget, notification only |
| `infra/terraform/modules/oidc/` | GitHub OIDC provider and the deployment trust policy |
| `infra/terraform/environments/` | One configuration per environment; local state lives here and is never committed |
| `infra/docker/` | Compose profiles and container support files |
| `infra/kubernetes/` | Kubernetes deployment assets |
| `infra/kubernetes/helm/` | Chart: Deployment, CronJob, Service, ConfigMap, Secret references, PVC, NetworkPolicy, ResourceQuota, LimitRange, RBAC |
| `configs/` | JSON configuration and the English, French and Spanish lexicons |
| `tests/` | Cross-package test suites |
| `tests/contracts/` | Adapter equivalence and schema conformance, including workflow JSON |
| `tests/integration/` | Adapters and use cases together, with mocks and local containers |
| `tests/e2e/` | Whole-tick scenarios and the failure simulations |
| `tests/fixtures/` | Recorded provider responses, Telegram batches, accepted and rejected plan JSON |
| `tests/policy/` | Repository rules: no comments, no secrets, infrastructure policy assertions |
| `docs/` | All prose explanation |
| `docs/architecture/` | This study: components, n8n, failure scenarios, engineering, cost and capacity |
| `docs/adr/` | The twelve decision records and their index |
| `docs/security/` | Threat model and privacy analysis |
| `docs/runbooks/` | Pause, resume, rotation, state backup, hard stop and recovery procedures |
| `scripts/` | Toolchain bootstrap and policy checks |
| `.github/` | Repository automation |
| `.github/workflows/` | The CI and deployment workflows |

## Testing strategy

Standard `testing` package only, table-driven, green under `-race`, no network, no sleep longer than 50 ms. Time comes from the `Clock` port so tests advance it instead of waiting.

| Category | Scope | Tools | Where it runs |
|---|---|---|---|
| Unit tests | Domain rules and pure arithmetic in every package | `go test -race`, table-driven cases | Alongside the code; `make test`; CI `gate` job |
| Contract tests | Every port implementation against its interface contract; every payload against `api/schemas/` | `go test`, JSON Schema fixtures | `tests/contracts`; CI `gate` job |
| Integration tests | Use cases wired to real adapters, SQLite in-process, mocked HTTP and Telegram | `go test`, `net/http/httptest` | `tests/integration`; CI `integration` job |
| End-to-end tests | A complete tick from scheduling to notification, and every failure simulation | `go test`, `cmd/jobradar mock` | `tests/e2e`; CI `integration` job |
| Provider adapter tests | Greenhouse, Lever and Ashby normalization, pagination, cache validators, unknown fields left unknown | `go test` over recorded responses in `tests/fixtures/` | `internal/infrastructure/providers`; CI `gate` job |
| Matching tests | Dimensions, hard and soft configuration, `unknown` scoring 0.5, the weighted sum and the threshold of 60 | `go test`, table-driven | `internal/domain/match`; CI `gate` job |
| Deduplication tests | All five stages, including alias-without-second-notification and the 30-day repost rule | `go test`, table-driven | `internal/domain/job`; CI `gate` job |
| Scheduler tests | Tier recomputation, `base x 2^failures x mode factor` with `±10%` jitter, due ordering, the 72-request ceiling | `go test`, fake clock, seeded jitter | `internal/application/scheduling`; CI `gate` job |
| Resource governor tests | Reserve, commit, release, expiry, concurrency, staleness caps, mode transitions, fail-closed | `go test -race`, fake store with conditional semantics | `pkg/resourcegovernor`; CI `gate` job |
| Database adapter tests | Single-table operations, conditional writes, throttling injection, TTL time filters, crash recovery | `go test`, SQLite in-process; DynamoDB Local as a local container in the `aws-emulation` profile | `tests/integration`; CI `integration` job |
| Telegram tests | Offset monotonicity, allowlist, replayed updates, 1 message per second per chat, 429 with `Retry-After` | `go test`, mocked Bot API endpoint | `internal/infrastructure/telegram`; CI `gate` job |
| n8n workflow contract tests | The seven exported definitions parse, validate against the schemas, carry no credential values and are inactive | `go test` reading `automation/n8n/workflows/*.json` | `tests/contracts`; CI `gate` job |
| Docker integration tests | Image builds, runs as non-root, read-only root filesystem, published bind address, restart recovery | Docker CLI driven by `go test` | `tests/integration`; CI `image` job |
| Kubernetes smoke tests | Chart installs on kind, CronJob `Forbid`, pod termination, probes, quota and limit objects present | kind, Helm, `go test` | `tests/e2e`; CI `kind` job |
| Terraform validation | Formatting and configuration validity for every module and environment | `terraform fmt -check`, `terraform validate` | CI `terraform` job |
| Infrastructure policy tests | Every prohibited resource and every required value, against accepted and rejected fixtures | `jq` assertions driven by `go test` | `tests/policy`; CI `terraform` job, then again on the real plan in the protected job |
| Security tests | Hostile URL and redirect table, body cap, injection corpus, secret-pattern scan, log field set | `go test` with an injected dialer | `tests/policy` and unit tests; CI `gate` job |

Hard prohibitions, asserted by the suites themselves:

| Prohibition | How it is guaranteed |
|---|---|
| No real Telegram message | The Bot API base URL is a test server; the production host is unreachable from the test binary |
| No contact with a recruiter | No code path submits an application; Apply is a URL button, and tests assert the absence of any outbound POST to a provider |
| No cloud resource created | No AWS credentials in the test environment; the AWS adapter is exercised against a local emulator or a fake |
| No live source quota consumed | Providers are served from `tests/fixtures/`; the mock subcommand serves the same fixtures locally |
| Resource safety outranks availability | Every failure simulation asserts the safe outcome, not the convenient one |

The 23 simulated failures are enumerated with their detection, behaviour, recovery and test in `docs/architecture/failure-scenarios.md`.

## CI/CD pipeline

GitHub Actions. Standard GitHub-hosted runners are free in public repositories (https://docs.github.com/en/billing/concepts/product-billing/github-actions), which is the premise for running the full matrix on every pull request.

Current state of the repository: `.github/workflows/ci.yml` has the jobs `gate` (`make gate` and the commit-trailer check), `audit`, `container` (multi-arch build, smoke, end-to-end and profile smoke tests, image scan), `kubernetes`, `infra`, `contract`, `dynamodb` (DynamoDB tests, Lambda zip, cost estimate) and `postgres`. It has no plan or deploy job. The table below is the design; its job names and path filters differ from the workflow.

| Stage | Job | Path filter | Caching | Human approval |
|---|---|---|---|---|
| 1 Formatting | `gate` | always | `.tools` | No |
| 2 Static analysis | `gate` | always | `.tools` | No |
| 3 Unit tests | `gate` | always | `.tools` | No |
| 4 Contract tests | `gate` | always | `.tools` | No |
| 5 Dependency auditing | `audit` | `go.mod`, `go.sum`, `scripts/bootstrap-tools.sh`, `.github/workflows/**` | `.tools` | No |
| 6 Integration tests | `integration` | Go sources, `configs/**`, `api/**`, `tests/**` | `.tools` | No |
| 7 Docker build | `image` | `Dockerfile`, `compose.yaml`, `infra/docker/**`, Go sources | `.tools`, local build cache | No |
| 8 Container security scanning | `image` | same as stage 7 | vulnerability database cache | No |
| 9 Terraform formatting and validation | `terraform` | `infra/terraform/**` | `.tools`, Terraform plugin cache | No |
| 10 Infrastructure policy validation | `terraform` | `infra/terraform/**`, `tests/policy/**`, `tests/fixtures/**` | `.tools` | No |
| 11 Helm linting | `helm` | `infra/kubernetes/helm/**` | `.tools` | No |
| 12 Local Kubernetes smoke tests | `kind` | `infra/kubernetes/helm/**`, `Dockerfile`, Go sources | `.tools`, kind node image | No |
| 13 Artifact packaging | `package` | after all preceding jobs pass | `.tools` | No |
| 14 Deployment planning | `plan` | `infra/terraform/**`, or manual dispatch | Terraform plugin cache | Environment gate, read-only role |
| 15 Human-approved deployment | `deploy` | never on pull request | Terraform plugin cache | Required reviewers |

Job dependencies:

```mermaid
flowchart TD
  GATE["gate: fmt, lint, unit, contract"]
  AUDIT["audit: dependencies and tool checksums"]
  INT["integration: adapters and end-to-end"]
  IMG["image: build and scan"]
  TF["terraform: fmt, validate, policy"]
  HELM["helm: lint and template policy"]
  KIND["kind: local cluster smoke"]
  PKG["package: lambda zip and image digest"]
  PLAN["plan: protected environment, read-only role"]
  DEPLOY["deploy: required reviewers"]
  GATE --> INT
  GATE --> IMG
  AUDIT --> PKG
  INT --> PKG
  IMG --> KIND
  HELM --> KIND
  TF --> PKG
  KIND --> PKG
  PKG --> PLAN
  PLAN --> DEPLOY
```

Execution rules:

| Rule | Detail |
|---|---|
| Path filtering | A `changes` job computes the changed file set with `git diff --name-only` against the base ref; downstream jobs read its outputs. No third-party filtering action is required |
| Docs-only changes | Run `gate` only, because the policy tests scan tracked files; every heavy job is skipped |
| Workflow changes | A change under `.github/workflows/**` runs every job, so the pipeline validates itself |
| Concurrency | `group: ci-${{ github.ref }}` with `cancel-in-progress: true`, already in place |
| Permissions | `contents: read` by default; `id-token: write` only in `plan` and `deploy` |
| Checkout credentials | `persist-credentials: false`, already in place |
| Timeouts | An explicit `timeout-minutes` on every job; the existing gate uses 15 |
| Action pinning | Every action reference is a full commit SHA. In use today: `actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1`, `actions/cache@55cc8345863c7cc4c66a329aec7e433d2d1c52a9`, `docker/setup-buildx-action@f87e5991a6d7451dcb8d9637bfbc97413f497069` and `aquasecurity/trivy-action@ed142fd0673e97e23eac54620cfb913e5ce36c25`. Any action added later is pinned the same way before it is merged |
| Tool pinning | `scripts/bootstrap-tools.sh` downloads Go, golangci-lint, Terraform and kind at fixed versions and verifies each SHA-256; `jq` is added the same way for stage 10 |
| Cloud identity | GitHub OIDC assumes the deployment role; no long-lived access key exists |
| Pull-request safety | No AWS credentials, no production state, no apply; policy checks run against committed fixture plans |

Caching detail:

| Cache | Path | Key |
|---|---|---|
| Toolchain, module cache, build cache, lint cache | `.tools` | `tools-${{ runner.os }}-${{ runner.arch }}-${{ hashFiles('scripts/bootstrap-tools.sh', 'go.sum') }}` |
| Terraform plugins | `.tools/tfplugins` | `tf-${{ runner.os }}-${{ hashFiles('infra/terraform/**/.terraform.lock.hcl') }}` |
| Container layers | `.tools/buildcache` | `build-${{ runner.os }}-${{ hashFiles('Dockerfile', 'go.sum') }}` |
| kind node image | `.tools/kind` | `kind-${{ runner.os }}-${{ hashFiles('scripts/bootstrap-tools.sh') }}` |

Nothing caches Terraform state, plan JSON or any credential.

Approval gates. Each of the following requires a protected environment with required reviewers, and `CODEOWNERS` review on the paths that implement it:

| Change requiring approval | Enforcing mechanism | Protected paths |
|---|---|---|
| `terraform apply` | `deploy` environment reviewers | `infra/terraform/**` |
| `terraform destroy` | Separate workflow, manual dispatch, same environment | `infra/terraform/**` |
| Production deployment | `deploy` environment reviewers | `infra/terraform/**`, `.github/workflows/**` |
| Resource limit increases | Reviewers plus the infrastructure policy assertions | `infra/terraform/**`, `configs/**` |
| Paid-capable integrations | Reviewers; the workflow ships inactive | `automation/n8n/**`, `configs/**` |
| Changes to financial safety controls | Reviewers on the governor and the mode configuration | `pkg/resourcegovernor/**`, `configs/**` |

## Observability

No hosted observability service is provisioned. Every measure below is derived from data the system already writes, or from the one log line it already emits.

| Measure | Derivation | Extra cost |
|---|---|---|
| Active sources | Count by state over the `SRC` partition already loaded by the discovery step | None |
| Source synchronization success rate | `successes / (successes + failures)` from counters in the `LEDGER#<yyyy-mm>/<day>` item written by the tick | None |
| Source failures | Per-source `consecutive_failures` and breaker state in the source item; daily total in the ledger | None |
| Jobs discovered per day | Ledger counter incremented in the same transaction as the job write | None |
| Relevant jobs discovered per day | Ledger counter incremented when a match reaches the threshold of 60 | None |
| Median discovery latency | Bucket histogram in the ledger; the bucket holding the 50th percentile is reported as a bound | None |
| P95 discovery latency | The same histogram; the bucket holding the 95th percentile is reported as a bound | None |
| Discovery-to-notification latency | `delivered_at - enqueued_at` from the outbox item, added to a second histogram when the item is deleted on delivery | None |
| Match acceptance rate | `(saved + applied) / notified` from ledger counters incremented on state transitions | None |
| Duplicate notification rate | `canonical_url_alias_hits / notifications_sent` from ledger counters | None |
| Lambda execution duration | Measured around the tick through the `Clock` port and emitted in the summary line | None |
| Source request volume | Per-host and per-provider request and byte counters from the fetch statistics, accumulated in the ledger | None |
| Resource quota utilization | `used / limit` and `claimed / cutoff` from the `QUOTA` period item the governor already reads | None |
| Current operating mode | `SYS/STATE`, already read by the control step | None |
| Estimated infrastructure cost | Consumed units multiplied by the official price pages; within an always-free allowance the estimate is zero | None |
| n8n integration backlog | `event_sequence - consumer_cursor_sequence`, both stored counters | None |
| Notification backlog | `outbox_depth` counter in `SYS/STATE`, updated in the same transaction as enqueue and delete | None |

Latency semantics. Discovery latency is `discovered_at - published_at` and is only computed when `published_at_verified` is true, which in practice means Ashby `publishedAt`. Greenhouse list results and all Lever postings have no verified publication time, so for those the system reports internal delay separately and labels publication delay as unknown. The buckets are fixed: up to 1 minute, 5 minutes, 15 minutes, 1 hour, 4 hours, 24 hours, more than 24 hours, and unknown. A percentile is reported as the bound of its bucket, never as an interpolated value that the data cannot support.

Logging. One JSON summary line per tick, about 400 bytes, with a fixed field set: timestamp, `correlation_id`, mode, sources due, sources fetched, requests, bytes, new jobs, changed jobs, matches, notifications sent, events appended, duration, unfinished count, and the reservation identifier. No bodies, no credentials, no chat identifiers, no personal data. The `correlation_id` is the tick identifier and appears in every integration event of that tick.

Cost of the observability itself:

| Quantity | Formula | Result | Allowance |
|---|---|---|---|
| Log ingestion per 31-day month | `44,640 ticks x 400 B` | 17.9 MB | 5 GB of ingestion, archive and Logs Insights scanning (https://aws.amazon.com/cloudwatch/pricing/) |
| Share of the log allowance | `17,856,000 / 5,368,709,120` | 0.33% | |
| Custom metrics | none published | 0 | 10 free metrics |
| Dashboards | none created | 0 | 3 free dashboards |
| Log retention | 7 days | bounded | retention is the control, not a paid feature |

Health summaries reach the candidate through Telegram: `/health` reports mode, last tick, lease holder and backlogs; `/stats` reports the daily counters; `/budget` reports per-resource `used`, `claimed`, `limit`, `cutoff` and the forecast. These reads reuse items the tick already touched, so monitoring cannot become an unbounded workload.

Local Prometheus-compatible [metrics](metrics.md) exist for `serve`, off by default. They add no hosted service. The Helm chart exposes them in `mode: server` only, to pods carrying the access label (see the [Kubernetes runbook](../runbooks/kubernetes.md)).

**Open assumptions**

| Assumption | Status |
|---|---|
| Lambda JSON logging with system log level WARN suppresses platform START/END/REPORT lines | Unverified assumption (facts.md item 6); duration is measured by the application, so the measure does not depend on it |
| Whether the Lambda allowance is shared between x86 and Arm, and current per-GB-second prices | Unverified assumption (facts.md item 2); the budget is computed as if shared and no paid price is quoted |
| Whether secondary-index capacity counts against the DynamoDB allowance | Unverified assumption (facts.md item 3), assumed yes; no secondary index is created |
| How fresh `GetFreeTierUsage` data is (assumed up to 24 h late); calls are free of charge ([AWS announcement, 2023-11-26](https://aws.amazon.com/about-aws/whats-new/2023/11/aws-free-tier-usage-getfreetierusage-api)) | Unverified assumption (facts.md item 4) |
| The 100 GB monthly data-transfer-out allowance | Unverified assumption (facts.md item 5) |
| Average job-board response size (assumed 150 KB) and fetch latency (assumed 400 ms) | Unverified assumption (facts.md item 10); request and byte counters replace it with measurement |
| Real rate limits, ETag and Last-Modified support of Greenhouse, Lever and Ashby | Unverified assumption (facts.md item 7) |
| NetworkPolicy enforcement by kind's default CNI | Unverified assumption (facts.md item 9); the smoke test asserts controller behaviour and must be extended with a policy-capable CNI before relying on network isolation |
| Runner minutes if the repository is made private | Unverified assumption; only public-repository runner usage is verified |
| The image vulnerability scanner and its database licence for CI use | Unverified assumption; the scanner is pinned by digest when stage 8 is implemented |
