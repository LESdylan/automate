## Deployment environments compared

The core business logic is shared; only the entry point, the scheduling authority, the persistence adapter and the secret source change between environments.

| Aspect | AWS serverless | Docker Compose | Kubernetes |
|---|---|---|---|
| Entry point | `cmd/lambda`, zip artifact with the binary named `bootstrap` on `provided.al2023`, arm64, 256 MB | `cmd/jobradar serve`, or `cmd/jobradar tick` for a single run | `cmd/jobradar tick` in a CronJob when `mode` is `cron`, `cmd/jobradar serve` in a Deployment when `mode` is `server` |
| Scheduler | EventBridge Scheduler `rate(1 minute)`, retry policy 0 attempts, event age 60 s; 60 x 24 x 31 = 44,640 invocations per 31-day month against 14,000,000 free invocations ([EventBridge pricing](https://aws.amazon.com/eventbridge/pricing/)) | Internal ticker inside `serve`; one process owns the schedule | CronJob `* * * * *` with `concurrencyPolicy: Forbid`, or the internal ticker in server mode; never both |
| Persistence | DynamoDB single table `jobradar`, provisioned 10 RCU and 15 WCU, no autoscaling, no streams, no PITR, no secondary index; headroom 25 - 10 = 15 RCU and 25 - 15 = 10 WCU of the regional allowance ([DynamoDB provisioned pricing](https://aws.amazon.com/dynamodb/pricing/provisioned/)) | SQLite file on a named volume, mirroring the same single-table layout; DynamoDB Local under the `aws-emulation` profile | SQLite on a PersistentVolumeClaim, single writer, one replica |
| Secrets | SSM Parameter Store SecureString, created outside Terraform; standard parameters and standard-throughput calls carry no additional charge ([SSM pricing](https://aws.amazon.com/systems-manager/pricing/)) | Local environment file that is never committed; no AWS account and no cloud secret store | Secret references consumed by the pod; the Secret objects are created outside the chart |
| Resource limits | 256 MB memory, 15 s timeout, tick deadline 15 s - 3 s = 12 s; worst case 15 s x 0.25 GB = 3.75 GB-s per tick and 44,640 x 3.75 = 167,400 GB-s per month against 400,000 GB-s ([Lambda pricing](https://aws.amazon.com/lambda/pricing/)); reserved concurrency 1 when the account quota allows ([reserved concurrency](https://docs.aws.amazon.com/lambda/latest/dg/configuration-concurrency.html)) | Requests 50m CPU and 64Mi, limits 500m CPU and 256Mi, one replica | The same requests and limits, plus a ResourceQuota and a LimitRange; one replica, no autoscaling |
| What is not required | Kubernetes, n8n, a container registry, a load balancer, a NAT gateway, an Elastic IP, RDS | An AWS account, Kubernetes, a public network interface | AWS, EKS, any paid managed cluster, a public LoadBalancer, paid ingress, paid storage classes |

The AWS column targets the always-free allowances, not a guarantee of zero charges: a Free plan account cannot be charged but ends after six months, while a Paid plan is pay-as-you-go beyond credits ([AWS account plans](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier.html)). Capacity scenario D from `decisions.md` does not fit those allowances and is out of scope for this deployment.

## Docker Compose architecture

Compose starts only the profiles that are explicitly selected, and every published port binds to `127.0.0.1` unless the operator configures another interface.

| Profile | Services | Volumes | Bound interface | Default |
|---|---|---|---|---|
| `core` | `jobradar` running `serve` with the SQLite adapter | `jobradar-data` holding the SQLite file and the write-ahead log | `127.0.0.1` only | Started |
| `aws-emulation` | `dynamodb-local`, plus `jobradar` configured with the DynamoDB adapter and the local endpoint | `dynamodb-data` for the local table files | `127.0.0.1` only | Off |
| `automation` | `n8n` with the editor reachable only from the host | `n8n-data` for credentials, workflows and the internal database | `127.0.0.1` only | Off |
| `development` | `mock-providers` and `mock-telegram`, both served by `cmd/jobradar mock` | None | `127.0.0.1` only | Off |

The `aws-emulation` profile replaces the persistence adapter, it does not add a second scheduler: the backend still runs once and still takes the lease. The `ai` profile (Ollama) and the `extended` profile (PostgreSQL, Redis) are deferred until their adapters exist; they are documented, not shipped, and no service for them is defined.

| Service | CPU request | CPU limit | Memory request | Memory limit |
|---|---|---|---|---|
| `jobradar` in every profile | 50m | 500m | 64Mi | 256Mi |
| `dynamodb-local` | Not fixed by `decisions.md`, see Open assumptions | Not fixed by `decisions.md` | Not fixed by `decisions.md` | Not fixed by `decisions.md` |
| `n8n` | Not fixed by `decisions.md`, see Open assumptions | Not fixed by `decisions.md` | Not fixed by `decisions.md` | Not fixed by `decisions.md` |
| `mock-providers`, `mock-telegram` | Not fixed by `decisions.md`, see Open assumptions | Not fixed by `decisions.md` | Not fixed by `decisions.md` | Not fixed by `decisions.md` |

Every service declares explicit limits before it is enabled; the values that `decisions.md` fixes are the container equivalent of capacity scenarios A and B, one replica.

| Image property | Value |
|---|---|
| Build stages | Multi-stage: a build stage with the pinned toolchain, a runtime stage carrying the binary and the CA bundle only |
| Architectures | arm64 and amd64 produced by cross-compilation, so no emulation step is needed |
| User | Non-root, with a fixed numeric uid and gid |
| Root filesystem | Read-only; the SQLite directory and a temporary directory are the only writable mounts |
| Credentials | None in the image or in the build arguments; injected at runtime from the environment or a mounted file |
| Shutdown | Graceful stop on SIGTERM: the running tick finishes inside its deadline, then the lease is released |
| Health | Health check on the local HTTP endpoint for `serve`; none for a one-shot `tick` |
| Base image | Minimal, pinned by digest, no shell utilities beyond what the entry point needs |

n8n stays optional and off by default: the Sustainable Use License 1.0 permits internal, non-commercial or personal use, restricts redistribution and is not an OSI-approved license ([n8n license](https://github.com/n8n-io/n8n/blob/master/LICENSE.md)).

## Kubernetes architecture

The Helm chart installs one namespace with either a CronJob or a Deployment, selected by the `mode` value, and the guardrail objects that bound what the workload may consume.

| Resource | Purpose | Key settings |
|---|---|---|
| Namespace | Isolates the release and its quota | One namespace per release |
| ServiceAccount | Identity for the pods | Minimal RBAC, no cluster-wide permissions, no cloud credentials |
| ConfigMap | Holds the JSON configuration | Lexicons, tiers, weights, host allowlist; no secret material |
| Secret references | Bot token, bearer token, optional database parameters | Referenced by name, created outside the chart, never templated from values |
| CronJob (`mode: cron`) | Runs `cmd/jobradar tick` once per minute | Settings in the table below |
| Deployment (`mode: server`) | Runs `cmd/jobradar serve` with the internal ticker | One replica, strategy `Recreate`, readiness and liveness probes on the local HTTP endpoint |
| Service | Stable in-cluster address for the API | ClusterIP only, no LoadBalancer and no Ingress |
| PersistentVolumeClaim | Holds the SQLite file | ReadWriteOnce, default storage class, mounted by the single writer |
| NetworkPolicy | Restricts traffic | Egress limited to the provider hosts, Telegram and the DNS resolver; ingress limited to the namespace |
| ResourceQuota | Caps namespace totals | Requests and limits for CPU and memory, object counts, one replica |
| LimitRange | Supplies defaults | Default requests and limits for any container that omits them |
| n8n component | Optional automation client | `n8n.enabled` is false by default |

| CronJob field | Value | Reason |
|---|---|---|
| `schedule` | `* * * * *` | The same one-minute authority as EventBridge on AWS |
| `concurrencyPolicy` | `Forbid` | A second Job must never start while one is running |
| `backoffLimit` | 0 | No scheduler retries; the next slot is the retry |
| `restartPolicy` | `Never` | A failed pod is not restarted inside the same slot |
| `activeDeadlineSeconds` | 45, proposed | Must stay below the 60 s interval; the tick deadline is then 45 s - 3 s = 42 s |
| `startingDeadlineSeconds` | 30, proposed | A missed slot is skipped instead of queued and run late |
| `successfulJobsHistoryLimit` | 1, proposed | Bounded object count in the namespace |
| `failedJobsHistoryLimit` | 1, proposed | Bounded object count in the namespace |

Only the interval, `Forbid` and zero retries come from `decisions.md`; the deadline and history values are proposals listed in Open assumptions.

Server mode uses one replica with `Recreate` for two reasons. SQLite is a single-writer file on a ReadWriteOnce claim, and the internal ticker is a scheduling authority, so a second pod would be a second writer and a second scheduler. `Recreate` terminates the old pod before the new one starts, while a rolling update would briefly run both. Horizontally scaling this Deployment is not supported without a different persistence strategy.

Never deployed automatically:

- Public LoadBalancer services and paid managed ingress.
- Managed clusters, including EKS, and any paid cluster.
- Unbounded autoscaling of pods or of database capacity.
- Paid cloud storage classes.
- PostgreSQL, Redis and Ollama, which are deferred.
- n8n, which is an optional component and off by default.

Local access uses `kubectl port-forward` to the pod or the ClusterIP Service, which binds to `127.0.0.1` on the operator workstation. Integration tests run on kind with `kind create cluster` and `kind delete cluster`; kind ships the default CNI kindnetd, and `disableDefaultCNI: true` allows a CNI such as Calico ([kind configuration](https://kind.sigs.k8s.io/docs/user/configuration/)). NetworkPolicy enforcement by the default CNI is an Unverified assumption, so the enforcement test runs on a CNI that documents enforcement. When the optional n8n component is enabled it runs as one replica with persistent storage, explicit resource limits, credentials in a Secret and an editor reachable only through port-forward; distributed queue mode is not enabled.

## Scheduling authority

Exactly one scheduler owns a source in each deployment, and n8n may only request a run through the API, which passes through the same lease and the same governor.

| Deployment | Owner of the schedule | How overlap is prevented | When the primary mechanism is unavailable |
|---|---|---|---|
| AWS serverless | EventBridge Scheduler `rate(1 minute)` | Reserved concurrency 1 caps the function at one execution; async retries 0 and event age 60 s drop stale invocations; every tick still takes the lease by conditional write on `SYS` / `LEASE#tick` | Reserved concurrency can be refused on accounts with a small quota ([reserved concurrency](https://docs.aws.amazon.com/lambda/latest/dg/configuration-concurrency.html), [account limits](https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html)); the database lease is then the only guard, with no scheduler retries and a timeout shorter than the interval |
| Docker Compose | The internal ticker in `serve` | One process and one ticker; a manual `tick` container takes the same lease and exits without fetching when the lease is held | The lease holder finishes or its lease expires; the next run settles the expired reservation as fully used |
| Kubernetes, `mode: cron` | The CronJob | `concurrencyPolicy: Forbid` plus the lease; `activeDeadlineSeconds` stays below the interval | Missed slots are skipped rather than queued |
| Kubernetes, `mode: server` | The internal ticker in the Deployment | One replica with `Recreate` plus the lease | A second replica is not supported with SQLite |
| n8n in any deployment | None | It pulls events and sends authenticated commands; a `run` command queues work that the lease and the governor still control | A refused reservation degrades the mode instead of bypassing the cutoff |

The lease is a conditional write, so the loser of a race does no work. A tick that cannot take the lease exits before reserving capacity, and a crash leaves an open reservation that the next tick settles as fully used, which means a crash never returns capacity.

| Quantity | Formula | Result |
|---|---|---|
| Tick deadline | timeout - 3 s | 15 s - 3 s = 12 s on AWS |
| Invocations per 31-day month | 60 x 24 x 31 | 44,640 |
| Worst-case compute per tick | 15 s x 0.25 GB | 3.75 GB-s |
| Worst-case compute per month | 44,640 x 3.75 GB-s | 167,400 GB-s of the 400,000 GB-s allowance ([Lambda pricing](https://aws.amazon.com/lambda/pricing/)) |
| Requests per tick ceiling | 12 s x 2 requests/s per host x 3 hosts | 72 |
| Requests per hour ceiling | 72 x 60 | 4,320 |
| DynamoDB headroom | 25 - 10 RCU and 25 - 15 WCU | 15 RCU and 10 WCU for the account's other tables |
| Source interval | base x failure backoff x mode factor, plus or minus 10% jitter; failure backoff is 2^failures capped at 24 h | Base intervals high 5 min, medium 20 min, normal 60 min, low 4 h |
| Effective account usage | max(local used this month, provider actual + local used in the last 24 h) | Over-counts on purpose, never by more than one day |
| Operating mode | Worst of utilization and forecast; forecast = used + recent velocity x time left | NORMAL under 50%, OPTIMIZED 50-70%, RESTRICTED 70-80%, CRITICAL 80-90%, PAUSED 90% and above |

The per-host token bucket of 2 requests/s with burst 4 is self-imposed, because all boards of one ATS share a hostname; only a small fast tier is therefore possible. Greenhouse states only that requests may be rate limited for security and traffic reasons ([Greenhouse Job Board API](https://docs.greenhouse.io/job-board.html)), and the only limit Lever documents is 2 application POSTs per second ([Lever Postings API](https://github.com/lever/postings-api/blob/master/README.md)). Telegram is polled with `getUpdates` inside the tick, which does not work if an outgoing webhook is set ([Telegram Bot API](https://core.telegram.org/bots/api)), so a command is answered within one interval, up to 60 s.

## Open assumptions

Every row below is an Unverified assumption. The first ten come from the known list in `facts.md`; the rest are specific to this document.

| Assumption | Consequence for the runtime environments |
|---|---|
| Whether the Lambda allowance is shared between x86 and Arm, and current per-GB-second prices | The arm64 choice assumes one shared allowance; no paid price is quoted anywhere |
| Whether calling `GetFreeTierUsage` is free and how fresh its data is, assumed up to 24 h late | Drives the 36 h and 72 h staleness caps on the operating mode ([GetFreeTierUsage](https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_freetier_GetFreeTierUsage.html)) |
| The concurrency limit of a brand-new AWS account | Reserved concurrency 1 may be refused, so the database lease must be sufficient on its own |
| NetworkPolicy enforcement by kind's default CNI | The enforcement test needs a CNI that documents enforcement, otherwise the policy is unproven |
| Real rate limits, ETag and Last-Modified support of Greenhouse, Lever and Ashby | The 2 requests/s per host bucket and the conditional-request path are self-imposed, not provider guarantees |
| Average job-board response size of 150 KB and fetch latency of 400 ms | Used to size the tick fetch budget and the container limits; measurements must replace them |
| The cutoff date between legacy and credit-based AWS accounts | The six-month Free plan limit may not apply to an older account |
| The 100 GB monthly data-transfer-out allowance | Fetch volume is assumed to stay inside it |
| Lambda JSON logging with system log level WARN suppressing platform START, END and REPORT lines | The log estimate of one 400-byte line per tick depends on it ([CloudWatch pricing](https://aws.amazon.com/cloudwatch/pricing/)) |
| Whether secondary-index capacity counts against the DynamoDB allowance | No secondary index is created, so the question does not change the design |
| Lever publication time and Ashby identity are undocumented | Tier recomputation treats them as unknown unless the response carries them |
| CPU and memory limits for `dynamodb-local`, `n8n` and the mock services | Values must be measured before those profiles are enabled; only the `jobradar` limits are fixed |
| CronJob `activeDeadlineSeconds` 45, `startingDeadlineSeconds` 30 and history limits of 1 | Proposed values; only the one-minute interval, `Forbid` and zero retries are binding |
| Applying the 3 s deadline margin to the pod deadline as well as the Lambda timeout | Gives a 42 s tick deadline in cron mode; to be confirmed against measured tick durations |
| Host port numbers for the Compose services | Chosen at implementation time; only the loopback binding is fixed |
