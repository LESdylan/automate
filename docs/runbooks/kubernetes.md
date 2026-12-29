# Kubernetes runbook

Optional portable deployment of JobRadar42 on kind or any conformant cluster. The same image,
subcommands (`serve`, `tick`, `health`, `mock`, `admin`) and JSON configuration as the Dockerfile
and Compose stacks are used. These scripts create and destroy only a local kind cluster; they never
create a cloud cluster.

## Prerequisites

| Requirement | Needed for | Notes |
|---|---|---|
| `make`, `bash`, `git`, `curl`, `tar`, `sha256sum` | Every target | The Makefile resolves the repository root with `git rev-parse` |
| `kind` | `k8s-up`, `k8s-down` | `make init` installs the pinned kind into `.tools/bin`; the scripts prefer `.tools/bin/kind` when present |
| `helm` | `k8s-up`, `k8s-smoke`, `k8s-lint` | From `PATH`; v3.20.1 is the version pinned in CI |
| `kubectl` | `k8s-up`, `k8s-smoke` | From `PATH`; must match the cluster minor version |
| Docker Engine | `k8s-up`, `k8s-smoke` | `make docker-build` builds `jobradar42:dev`; kind loads it from the local image store |
| Network access | `k8s-up`, `k8s-smoke` | Pulls the pinned kind node image, the Calico images from `quay.io`, the n8n image when enabled, and the `busybox` probe image |

No AWS account, registry login or real Telegram token is required. `k8s-up` creates a development
Secret with the placeholder token `dev-token`, exactly as the Compose development profile does.

## Deploy

`make k8s-up` runs `scripts/k8s-up.sh`.

| Step | Action |
|---|---|
| 1 | Create the kind cluster `jobradar42` from `infra/kubernetes/kind/cluster.yaml` if it is absent |
| 2 | Apply the pinned Calico manifest, wait for `calico-node` and for the node to become `Ready` |
| 3 | `make docker-build` builds `jobradar42:dev` |
| 4 | `kind load docker-image jobradar42:dev` loads the image into the cluster |
| 5 | Create the namespace `jobradar42` and the Secret `jobradar-telegram` (key `token`) if absent |
| 6 | `helm upgrade --install` the chart in `mode=server` with `mock.enabled=true` and a development configuration pointing the provider and Telegram base URLs at `http://jobradar42-mock:8081`, `allow_private_networks=true`, tick interval `2s` |
| 7 | Wait for the mock and backend Deployments to roll out |

The kind configuration sets `disableDefaultCNI: true` and `podSubnet: 192.168.0.0/16`, then step 2
installs Calico. kind ships kindnetd by default, which does not enforce NetworkPolicy;
`disableDefaultCNI: true` allows a CNI such as Calico
([kind configuration](https://kind.sigs.k8s.io/docs/user/configuration/)). The pod subnet matches
Calico's default IP pool so the two agree without editing the manifest. Step 2 refuses to run on a
cluster that still has the `kindnet` DaemonSet: run `make k8s-down` first, because two CNIs cannot
share a node. Calico runs in `kube-system`, outside the release namespace and its quota.

The chart installs into the release namespace; it does not create the Namespace, the Secret or a
storage class. The ServiceAccount mounts no API token and has no Role. kind ships the `standard`
local-path storage class, which satisfies the ReadWriteOnce claim with the cluster default.

| Object | Name | Purpose |
|---|---|---|
| ServiceAccount | `jobradar42` | Pod identity, `automountServiceAccountToken: false`, no Role |
| ConfigMap | `jobradar42` | The JSON configuration at `/etc/jobradar/jobradar.json` |
| Secret reference | `jobradar-telegram` | Telegram token, created outside the chart, never templated from values |
| PersistentVolumeClaim | `jobradar42` | ReadWriteOnce, `1Gi`, cluster default storage class, mounted at `/data`; not created with `driver: postgres` |
| ResourceQuota | `jobradar42` | Caps namespace CPU, memory and object counts |
| LimitRange | `jobradar42` | Default requests `50m`/`64Mi`, default limits `500m`/`256Mi`, max `1`/`1Gi` |
| NetworkPolicy | `jobradar42-default-deny`, `jobradar42-allow` | Default-deny ingress and egress, then explicit allows |
| Deployment + Service | `jobradar42` | `serve`, one replica, `Recreate`, ClusterIP `8080` |
| Deployment + Service | `jobradar42-mock` | `mock`, memory driver, ClusterIP `8081`, only when `mock.enabled` |

The quota and the LimitRange are sized for the largest combination of backend, mock, n8n
and probes. PostgreSQL together with n8n needs a lower Helm history; see [PostgreSQL](#postgresql):

| Quantity | Formula | Result |
|---|---|---|
| `limits.cpu` | backend 500m + one terminating backend 500m + mock 500m + n8n 1000m + 3 probes x 50m | 2650m, cap `3` |
| `limits.memory` | 256Mi + 256Mi + 256Mi + 1024Mi + 3 x 32Mi | 1888Mi, cap `2Gi` |
| `requests.cpu` | 50m + 50m + 50m + 100m + 3 x 10m | 280m, cap `1` |
| `requests.memory` | 64Mi + 64Mi + 64Mi + 256Mi + 3 x 16Mi | 496Mi, cap `1Gi` |
| `pods` | backend + terminating backend + mock + n8n + 3 probes | 7, cap `10` |
| `secrets` | 10 Helm revision Secrets (default `--history-max`) + Telegram + n8n | 12, cap `12` |
| LimitRange `max` | n8n limit `1` CPU / `1Gi` is the largest single container | `1` / `1Gi` |

The smoke test alone uses backend 500m + mock 500m + 3 probes x 50m = 1150m of `limits.cpu` and
256Mi + 256Mi + 3 x 32Mi = 608Mi of `limits.memory`. Every probe pod declares its own requests and
limits; a pod that omits them would inherit the LimitRange default of `500m`/`256Mi` and three of
them would exhaust the namespace quota.

## Inspect

Access is by `kubectl exec` and `kubectl port-forward` bound to `127.0.0.1` only. There is no
Ingress and no LoadBalancer.

| Goal | Command |
|---|---|
| Pods and jobs | `kubectl -n jobradar42 get pods,jobs -l app.kubernetes.io/instance=jobradar42` |
| Backend logs | `kubectl -n jobradar42 logs -l app.kubernetes.io/component=backend` |
| Health | `kubectl -n jobradar42 exec deploy/jobradar42 -- /jobradar health` |
| Governor counters | `kubectl -n jobradar42 exec deploy/jobradar42 -- /jobradar admin usage` |
| Pause state and mode | `kubectl -n jobradar42 exec deploy/jobradar42 -- /jobradar admin status` |
| Manual pause / resume | `kubectl -n jobradar42 exec deploy/jobradar42 -- /jobradar admin pause -reason maintenance` then `admin resume` |
| API on the workstation | `kubectl -n jobradar42 port-forward svc/jobradar42 8080:8080 --address 127.0.0.1` |
| n8n editor (when enabled) | `kubectl -n jobradar42 port-forward svc/jobradar42-n8n 5678:5678 --address 127.0.0.1` |

The runtime image is distroless and ships no shell; `kubectl exec` can only run `/jobradar`
subcommands, not `sh`, `id` or `curl`.

## Switch mode

`mode` selects the scheduling authority; exactly one owns the schedule. Switch with a Helm upgrade
that reuses the installed values:

| Mode | Workload | Scheduler | Command |
|---|---|---|---|
| `server` | Deployment, one replica, `Recreate` | Internal ticker in `serve` | `helm upgrade jobradar42 infra/kubernetes/helm/jobradar42 -n jobradar42 --reuse-values --set mode=server` |
| `cronjob` | CronJob `* * * * *`, `concurrencyPolicy: Forbid` | The CronJob | `helm upgrade jobradar42 infra/kubernetes/helm/jobradar42 -n jobradar42 --reuse-values --set mode=cronjob` |

| CronJob field | Value | Reason |
|---|---|---|
| `schedule` | `* * * * *` | The same one-minute authority as EventBridge on AWS |
| `concurrencyPolicy` | `Forbid` | A second Job must never start while one runs |
| `backoffLimit` | 0 | No scheduler retries; the next slot is the retry |
| `restartPolicy` | `Never` | A failed pod is not restarted inside the same slot |
| `activeDeadlineSeconds` | 45 | Below the 60 s interval; tick deadline is then 45 s - 3 s = 42 s |
| `startingDeadlineSeconds` | 30 | A missed slot is skipped instead of queued and run late |
| `successfulJobsHistoryLimit` / `failedJobsHistoryLimit` | 1 / 1 | Bounded object count |

Only the one-minute interval, `Forbid` and zero retries are binding from `decisions.md`; 45, 30 and
the history limits are proposals listed in Open assumptions.

## Optional features

Each option is off by default. The keys under `config` are the keys of the JSON configuration;
`values.schema.json` applies the value ranges of the binary and rejects unknown keys.

| Option | Values that turn it on | What the render adds |
|---|---|---|
| [Metrics](#metrics) | `config.metrics.enabled` | Container port, Service port, NetworkPolicy ingress |
| [PostgreSQL](#postgresql) | `config.storage.driver: postgres`, `postgres.secretName`, `postgres.egress` | DSN environment variable from the Secret, NetworkPolicy egress; no SQLite claim |
| [AI stage](#ai-stage) | `config.ai.enabled`, `config.ai.base_url`, `config.ai.model`, an `inference_operations` limit, `ai.egress.podLabels` | NetworkPolicy egress |
| [RSS feeds](../providers/rss.md) | `config.providers.feeds`, plus a seed in `config.discovery.seeds` | Configuration only |
| Seeds and matching limits | `config.discovery` | Configuration only |
| [Users](../architecture/multi-user.md) | `config.users` | Configuration only |
| Telegram admins | `config.telegram.admin_user_ids` | Configuration only |
| [Source discovery](../architecture/source-discovery.md) | `config.source_discovery.enabled` and an admin | Configuration only |

Complete examples are in `infra/kubernetes/helm/jobradar42/ci/`; `make k8s-lint` renders each of them.
Put the values in a file and apply it with `helm upgrade --install ... -f values.local.yaml`.

| Topic | Behaviour |
|---|---|
| Lists | A list replaces the default list. `config.governor.limits` must repeat `scheduler_invocations` |
| Telegram IDs in `config.users` | Strings: quote them |
| Personal data | `config.users` is stored in the ConfigMap in clear text. Keep the values file out of the repository |
| Applying a configuration-only change | A running server pod keeps its old configuration. Run `kubectl -n jobradar42 rollout restart deployment/jobradar42`. CronJob pods read the new one on the next run |
| HTTPS egress | Feeds are reachable on TCP 443 only |
| Upgrading a release made with an older chart | Use `--reset-then-reuse-values` instead of `--reuse-values`, which omits the new chart defaults |

### Render failures

The binary reports a bad configuration only as `invalid configuration`, so the chart stops these cases
before anything is installed:

| Case | Message contains |
|---|---|
| Metrics in `mode: cronjob` | `config.metrics.enabled needs mode server` |
| PostgreSQL without a Secret name or key | `postgres.secretName and postgres.secretKey` |
| PostgreSQL without a network destination | `postgres.egress.podLabels or postgres.egress.cidr` |
| AI stage without an address or a model | `config.ai.base_url and config.ai.model` |
| AI address that is not a private IP address, without `allow_remote` | `config.ai.base_url must use a private IP address` |
| AI stage without its governor limit | `governor limit for inference_operations` |
| AI stage without pod labels | `ai.egress.podLabels` |
| Telegram admin missing from the allowed IDs | `must also be in config.telegram.allowed_user_ids` |
| Source discovery without an admin or `auto_activate` | `config.source_discovery.enabled needs an admin` |

Some rules between fields are checked only by the binary at start-up: duplicate users or feeds, an RSS
seed without a feed, `discovery.user_ids` that names no user, and Telegram ID lists that disagree with
the roles in `users`.

### Metrics

`mode: server` only. The listener defaults to `0.0.0.0:9090` inside the pod; change the port with
`config.metrics.listen`, for example `0.0.0.0:9100`. The scrape has no token, so access depends on the
NetworkPolicy: only pods labelled `jobradar42/access=allowed` in the release namespace can connect.
From the workstation:

```sh
kubectl -n jobradar42 port-forward svc/jobradar42 9090:9090 --address 127.0.0.1
```

Set `config.metrics.enabled=false` in the same command that switches to `mode=cronjob`.

### PostgreSQL

The chart uses an existing database. Create the Secret first; the file holds only the DSN, without a final newline:

```sh
kubectl -n jobradar42 create secret generic jobradar-postgres --from-file=dsn=./postgres.dsn
```

| Value | Default | Meaning |
|---|---|---|
| `postgres.secretName` / `postgres.secretKey` | empty / `dsn` | The Secret that holds the DSN |
| `config.storage.dsn_env` | `JOBRADAR_POSTGRES_DSN` | Environment variable that receives it |
| `postgres.egress.podLabels` | empty | Labels of the database pods |
| `postgres.egress.namespaceLabels` | empty | Labels of their namespace; empty means the release namespace |
| `postgres.egress.cidr` | empty | IPv4 range of a database outside the cluster; `/0` is rejected |
| `postgres.egress.port` | `5432` | Port of the database pod or host |

When both `podLabels` and `cidr` are set, both destinations are allowed.

**Switching an installed release from SQLite to PostgreSQL makes Helm delete the SQLite volume claim.**
The chart does not migrate data. Copy the database file elsewhere first if you need it. Whether the
volume survives depends on the reclaim policy of the storage class.

The replica maximum stays 1. The DSN Secret counts towards the `secrets` quota of 12: with n8n enabled
too, pass `--history-max 9` to Helm, because `9 + Telegram + n8n + PostgreSQL = 12`.

### AI stage

The model server must already run in the cluster; the chart does not deploy Ollama. Its address must be
a **private IP address written as a number**, such as `http://10.96.0.50:11434`:

| Address in `config.ai.base_url` | Result |
|---|---|
| Fixed ClusterIP of the model Service, in `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16` or `fc00::/7` | Works. Set `spec.clusterIP` on that Service so the address survives a re-creation |
| Pod IP | Accepted, but changes when the pod is replaced |
| Service DNS name, such as `http://ollama.ollama.svc:11434` | Refused by the binary, which does not resolve names before it checks them |
| `localhost` or `127.0.0.1` | Refused by the chart: it is the JobRadar42 pod itself |
| ClusterIP outside those private ranges | Refused by the binary |

`config.ai.allow_remote: true` turns this check off. It then also accepts a public address, so candidate
skills and job excerpts could leave the cluster. Leave it false and use a fixed ClusterIP.

`ai.egress.podLabels` and `ai.egress.namespaceLabels` select the model pods, and `ai.egress.port`
(default `11434`) is the port of the **pod**, which can differ from the Service port in the URL. Run the
model server in another namespace: the LimitRange here caps a container at `1Gi`.

### Compose only

| Not available in the chart | Reason |
|---|---|
| [Telegram webhook mode](telegram.md#webhook-mode) | Telegram must reach the pod from the internet, and this chart never creates public ingress. The schema rejects `config.telegram.mode` and `config.telegram.webhook`; the chart uses polling |
| Starting PostgreSQL or Ollama | The chart deploys neither. Use the [Compose profiles](local.md#compose-profiles) |
| `source_discovery.candidate_files` | The chart has no way to mount the files, and a missing file stops start-up |
| Automation API (`http.enabled`) and the `candidate` block | The schema has no keys for them. For one user, use `config.users` with one entry |
| `telegram.chat_id`, `telegram.max_messages_per_tick`, `telegram.max_notifications_per_user_per_day` | The schema has no keys for them; the binary defaults apply |

## Smoke test

`make k8s-smoke` runs `scripts/k8s-smoke.sh` against the cluster created by `k8s-up`. Each step
prints its name and stops at the first failure.

| Step | Check |
|---|---|
| 1 | `helm lint --strict` and `helm template` for both modes, piped to `kubectl apply --dry-run=server` |
| 2 | Server pod ready; `health` passes; governor usage grows; the pod is deleted, the replacement becomes ready and usage did not go back (state survived on the PVC); a loopback port-forward answers `/readyz` |
| 3 | Metrics are enabled with a Helm upgrade. NetworkPolicy enforcement: an unlabelled probe pod cannot reach the backend Service, a probe pod carrying `jobradar42/access=allowed` can, and a backend-labelled probe pod cannot reach a non-allowed destination while DNS and the mock egress work; the labelled pod can scrape `/metrics` on `9090` and the unlabelled pod cannot |
| 4 | CronJob mode, with metrics disabled again: a tick job completes; with a schedule shorter than a deliberately slow run, no two job pods run at once (`Forbid` observed) |
| 5 | The pod runs as `65532` with a read-only root filesystem, all capabilities dropped and `allowPrivilegeEscalation: false` |

Step 3 runs on the CNI that `k8s-up` installs (Calico), because kind's default kindnetd does not
enforce NetworkPolicy ([kind configuration](https://kind.sigs.k8s.io/docs/user/configuration/)).
Enforcement by the default CNI is an Unverified assumption. If the cluster in front of the script
does not enforce the policy, step 3 prints that the policy is not enforced and exits non-zero; it
never skips the check.

Three probe pods are created in the release namespace, each declaring `10m`/`16Mi` requests and
`50m`/`32Mi` limits so they fit the quota:

| Probe | Labels | Expected |
|---|---|---|
| `np-allowed` | `jobradar42/access=allowed` | Reaches the backend Service on `8080` and `9090` |
| `np-denied` | `probe=denied` | Reaches the mock (its exec path works) but not the backend Service on either port |
| `np-egress` | the backend selector labels plus `jobradar42/access=allowed` | Reaches the mock and DNS, but not the backend Service on `8080` |

`np-egress` is a Job, not a bare pod, and its readiness probe fails on purpose. A bare pod carrying
the backend selector labels would be adopted by the backend ReplicaSet and deleted as a second
replica, and a Ready pod with those labels would be published as a backend Service endpoint and
would receive half the probe traffic. Job ownership prevents the adoption; the failing readiness
probe keeps it out of the Service endpoints while `kubectl exec` still works.

The runtime `tick` is fast and bounded. The smoke release sets no `config.discovery.seeds`, so it
fetches nothing. To observe `Forbid` with a run longer
than the 60 s schedule, step 4 patches the CronJob `jobTemplate` to run the long-lived `mock`
subcommand with `activeDeadlineSeconds: 75` and lets the controller schedule that slow job itself,
so the observed job is a real scheduled job owned by the CronJob. It then watches from the job's
`startTime` until `startTime + 70 s`, which crosses at least one minute boundary and stops before
the 75 s deadline, and asserts that no new job object appears and that at most one job pod runs at
once. Step 5 upgrades back to `server`, which deletes the patched CronJob. `Forbid` is a property of
the CronJob controller, independent of the container command.

## Destroy

`make k8s-down` runs `scripts/k8s-down.sh`, which deletes the kind cluster `jobradar42`. It is
idempotent: an absent cluster is reported and nothing is deleted. Deleting the cluster removes the
namespace, the PVC and every job, match and governor counter it holds.

## SQLite single-writer rule

SQLite is a single-writer file on a ReadWriteOnce claim. The chart enforces one writer:

| Mechanism | Effect |
|---|---|
| `replicas: 1`, schema maximum 1 | A second backend replica is rejected by `values.schema.json` |
| Deployment strategy `Recreate` | The old pod terminates before the new one starts; a rolling update would briefly run two writers |
| CronJob `concurrencyPolicy: Forbid` | A second tick never overlaps the first |
| Database lease | Every tick takes the lease by conditional write; the loser of a race does no work |
| No HorizontalPodAutoscaler | Horizontal scaling is unsupported without a different persistence strategy |

A crash leaves an open reservation that the next tick settles as fully used, so a crash never
returns capacity.

## What is deliberately absent

| Absent | Why |
|---|---|
| Ingress and paid managed ingress | No public HTTP surface; access is loopback port-forward only |
| LoadBalancer Service | The schema rejects any Service type other than ClusterIP |
| HorizontalPodAutoscaler | Single-writer SQLite and one scheduling authority; no unbounded scaling |
| Cloud storage classes | The claim uses the cluster default; no paid storage is provisioned |
| Managed clusters (EKS or any paid cluster) | Only a local kind cluster is created; a cloud cluster needs explicit human approval |
| Namespace, Secret values, storage class | Created outside the chart; the chart references the Secret by name and never contains a secret value |
| RBAC Role or ClusterRole | The ServiceAccount needs no API access; `automountServiceAccountToken: false` |
| PostgreSQL and Ollama workloads | The chart connects to instances that already run; see [Optional features](#optional-features) |
| [Telegram webhook mode](telegram.md#webhook-mode) | It needs public ingress; the schema rejects it |
| Redis | Not built |
| n8n distributed queue mode | One replica, SQLite, no queue; the Sustainable Use License 1.0 permits internal or personal use and is not OSI-approved ([n8n license](https://github.com/n8n-io/n8n/blob/master/LICENSE.md)) |
| n8n by default | `n8n.enabled` is false; it is an optional automation client, never a second scheduler |

The optional n8n component runs as one replica with a ReadWriteOnce claim, explicit resource limits,
its encryption key from the Secret `jobradar-n8n`, ClusterIP only, and a NetworkPolicy allowing it to
reach only the backend and DNS, plus HTTPS egress when `n8n.httpsEgress` is true. Its editor is
reachable only through port-forward.

## No cloud cluster

`k8s-up`, `k8s-down` and `k8s-smoke` talk only to a local kind cluster through `kind`, `kubectl` and
`helm`. They never call a cloud API, never create EKS or any managed cluster, and never provision
paid infrastructure. The kind node image and the n8n image are pinned by digest. The other images
pulled are Calico (CNI, pinned by release tag in `k8s-up.sh`) and the `busybox` probe used by the
NetworkPolicy test. The only network fetch outside the cluster is the Calico manifest over HTTPS.

## Open assumptions

Every row is an Unverified assumption. Containers and a cluster cannot run in the authoring sandbox,
so `make k8s-lint` (helm lint and template) was executed here, but the full kind scripts were not.

| Assumption | Consequence if it does not hold |
|---|---|
| NetworkPolicy egress is checked against the pod address and pod port, after the ClusterIP is translated | `ai.egress.port` and `postgres.egress.port` would have to be the Service port, and the peer the ClusterIP |
| The cluster allows a Service to request a fixed private ClusterIP such as `10.96.0.50` | Use an address from the Service range of the cluster; without a private one, the AI stage cannot be used with `allow_remote: false` |
| PostgreSQL and the AI stage work from a pod in a cluster | Only the rendered manifests and the configuration were checked; the smoke test covers neither |
| NetworkPolicy enforcement by kind's default CNI (kindnetd) | It does not enforce; `k8s-up` therefore disables it and installs Calico, and step 3 fails loudly if the policy is still not enforced |
| Calico `v3.33.1` from `https://raw.githubusercontent.com/projectcalico/calico/v3.33.1/manifests/calico.yaml` enforces NetworkPolicy on kind with Kubernetes 1.37 | The manifest URL and tag were fetched on 2026-12-29 and use only stable API versions, but this source is not in `facts.md`; if Calico does not run on this node image, step 2 of `k8s-up` fails and step 3 cannot be proven |
| `podSubnet: 192.168.0.0/16` matches Calico's default IP pool and does not collide with the workstation LAN | A collision would shadow LAN routes inside the node; cluster-internal traffic used by the smoke test is unaffected |
| The `busybox:1.37` probe image pulls from Docker Hub by tag | Step 3 cannot start its probe pods; the image is not pinned by digest |
| The kind local-path provisioner creates the volume directory world-writable | A root-owned directory would block SQLite writes as `65532`; an ownership fix would be needed |
| CronJob `activeDeadlineSeconds` 45, `startingDeadlineSeconds` 30 and history limits of 1 | Proposed values; only the one-minute interval, `Forbid` and zero retries are binding |
| Applying the 3 s deadline margin to the pod deadline | Gives a 42 s tick deadline in cron mode; to be confirmed against measured tick durations |
| ResourceQuota and LimitRange caps (formulas in the Deploy section) | Chosen to bound backend + mock + n8n + three probes + one terminating pod; measurements must replace them |
| Observing `Forbid` with the long-lived `mock` subcommand instead of a slow `tick` | The binary's `tick` is fast and bounded, so a genuinely slow tick cannot be produced; the controller behavior under test is identical |
| Asserting the effective pod `securityContext` for step 5 | Distroless has no shell, so an in-container `id` or write test is not possible; the kubelet-enforced context is asserted instead |
| `helm` and `kubectl` on the host match the versions used here | Older clients may reject `--dry-run=server` or the batch/v1 CronJob fields |
