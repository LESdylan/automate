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
| PersistentVolumeClaim | `jobradar42` | ReadWriteOnce, `1Gi`, cluster default storage class, mounted at `/data` |
| ResourceQuota | `jobradar42` | Caps namespace CPU, memory and object counts |
| LimitRange | `jobradar42` | Default requests `50m`/`64Mi`, default limits `500m`/`256Mi`, max `1`/`1Gi` |
| NetworkPolicy | `jobradar42-default-deny`, `jobradar42-allow` | Default-deny ingress and egress, then explicit allows |
| Deployment + Service | `jobradar42` | `serve`, one replica, `Recreate`, ClusterIP `8080` |
| Deployment + Service | `jobradar42-mock` | `mock`, memory driver, ClusterIP `8081`, only when `mock.enabled` |

The quota and the LimitRange are sized for the largest combination the chart can install, so no
supported combination is rejected by admission:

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

## Smoke test

`make k8s-smoke` runs `scripts/k8s-smoke.sh` against the cluster created by `k8s-up`. Each step
prints its name and stops at the first failure.

| Step | Check |
|---|---|
| 1 | `helm lint --strict` and `helm template` for both modes, piped to `kubectl apply --dry-run=server` |
| 2 | Server pod ready; `health` passes; governor usage grows; the pod is deleted, the replacement becomes ready and usage did not go back (state survived on the PVC); a loopback port-forward answers `/readyz` |
| 3 | NetworkPolicy enforcement: an unlabelled probe pod cannot reach the backend Service, a probe pod carrying `jobradar42/access=allowed` can, and a backend-labelled probe pod cannot reach a non-allowed destination while DNS and the mock egress work |
| 4 | CronJob mode: a tick job completes; with a schedule shorter than a deliberately slow run, no two job pods run at once (`Forbid` observed) |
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
| `np-allowed` | `jobradar42/access=allowed` | Reaches the backend Service on `8080` |
| `np-denied` | `probe=denied` | Reaches the mock (its exec path works) but not the backend Service |
| `np-egress` | the backend selector labels plus `jobradar42/access=allowed` | Reaches the mock and DNS, but not the backend Service on `8080` |

`np-egress` is a Job, not a bare pod, and its readiness probe fails on purpose. A bare pod carrying
the backend selector labels would be adopted by the backend ReplicaSet and deleted as a second
replica, and a Ready pod with those labels would be published as a backend Service endpoint and
would receive half the probe traffic. Job ownership prevents the adoption; the failing readiness
probe keeps it out of the Service endpoints while `kubectl exec` still works.

The runtime `tick` is fast and bounded. The chart's `config` schema has no `discovery` key, so
it cannot declare sources and a fresh install fetches nothing. To observe `Forbid` with a run longer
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
| PostgreSQL, Ollama | The adapters exist, but the chart does not wire them; use [Compose](local.md#compose-profiles) |
| [Metrics](../architecture/metrics.md), [webhook mode](telegram.md#webhook-mode), [RSS feeds](../providers/rss.md), [users](../architecture/multi-user.md), [source discovery](../architecture/source-discovery.md) | `values.schema.json` has no keys for them |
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
