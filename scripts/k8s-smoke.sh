#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

namespace="jobradar42"
release="jobradar42"
chart="infra/kubernetes/helm/jobradar42"
probe_image="busybox:1.37"
access_key="jobradar42/access"
access_value="allowed"
backend_selector="app.kubernetes.io/name=jobradar42,app.kubernetes.io/instance=$release,app.kubernetes.io/component=backend"
pf_pid=""

k() { kubectl -n "$namespace" "$@"; }
step() { printf '%s\n' "$*"; }
fail() { printf '%s\n' "$*" >&2; exit 1; }

backend_pod() {
  k get pods -l "$backend_selector" --sort-by=.metadata.creationTimestamp \
    -o jsonpath='{.items[-1].metadata.name}' 2>/dev/null || true
}

usage() {
  local pod
  pod="$(backend_pod)"
  [[ -n "$pod" ]] || return 0
  k exec "$pod" -- /jobradar admin usage 2>/dev/null |
    sed -n 's/.*"Used":{[^}]*"scheduler_invocations":\([0-9]\{1,\}\).*/\1/p' || true
}

wait_usage() {
  local target="$1" value="" tries=0
  while [[ "$tries" -lt 90 ]]; do
    value="$(usage)"
    if [[ -n "$value" ]] && [[ "$value" -gt "$target" ]]; then
      printf '%s' "$value"
      return 0
    fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

wait_ready() {
  local exclude="$1" tries=0 name ready
  while [[ "$tries" -lt 180 ]]; do
    name="$(backend_pod)"
    if [[ -n "$name" ]] && [[ "$name" != "$exclude" ]]; then
      ready="$(k get pod "$name" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true)"
      if [[ "$ready" = "True" ]]; then
        printf '%s' "$name"
        return 0
      fi
    fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

wait_pod_gone() {
  local name="$1" tries=0
  while [[ "$tries" -lt 60 ]]; do
    k get pod "$name" >/dev/null 2>&1 || return 0
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

wait_running() {
  local selector="$1" tries=0 phase
  while [[ "$tries" -lt 120 ]]; do
    phase="$(k get pods -l "$selector" -o jsonpath='{.items[0].status.phase}' 2>/dev/null || true)"
    if [[ "$phase" = "Running" ]]; then
      return 0
    fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

wait_job_succeeded() {
  local tries=0 completed
  while [[ "$tries" -lt 120 ]]; do
    completed="$(k get jobs -o jsonpath='{.items[?(@.status.succeeded==1)].metadata.name}' 2>/dev/null || true)"
    if [[ -n "$completed" ]]; then
      return 0
    fi
    tries=$((tries + 1))
    sleep 1
  done
  return 1
}

probe_get() {
  local pod="$1" url="$2"
  k exec "$pod" -- wget -q -O /dev/null -T 5 "$url"
}

probe_reaches() {
  local pod="$1" url="$2" tries=0
  while [[ "$tries" -lt 15 ]]; do
    if probe_get "$pod" "$url"; then
      return 0
    fi
    tries=$((tries + 1))
    sleep 2
  done
  return 1
}

probe_blocked() {
  local pod="$1" url="$2" tries=0
  while [[ "$tries" -lt 2 ]]; do
    if probe_get "$pod" "$url"; then
      return 1
    fi
    tries=$((tries + 1))
  done
  return 0
}

create_probe_pod() {
  local name="$1" label="$2"
  [[ -n "$label" ]] || fail "probe pod $name needs a label"
  k create -f - >/dev/null <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: $name
  labels:
    $label
spec:
  restartPolicy: Never
  terminationGracePeriodSeconds: 1
  containers:
    - name: probe
      image: $probe_image
      command: ["sleep", "3600"]
      resources:
        requests:
          cpu: 10m
          memory: 16Mi
        limits:
          cpu: 50m
          memory: 32Mi
EOF
}

count_words() {
  local text="$1"
  printf '%s' "$text" | wc -w | tr -d ' '
}

cleanup() {
  if [[ -n "$pf_pid" ]]; then
    kill "$pf_pid" >/dev/null 2>&1 || true
  fi
  k delete pod np-allowed np-denied --ignore-not-found --wait=false --grace-period=1 >/dev/null 2>&1 || true
  k delete job np-egress --ignore-not-found --wait=false >/dev/null 2>&1 || true
}
trap cleanup EXIT

k get deployment "$release" >/dev/null 2>&1 || fail "release $release not installed; run scripts/k8s-up.sh first"

step "1/5 helm lint and server-side dry-run for both modes"
helm lint --strict "$chart" || fail "helm lint failed"
for mode in cronjob server; do
  helm template "$release" "$chart" --namespace "$namespace" --set mode="$mode" --set mock.enabled=true |
    k apply --dry-run=server -f - || fail "server-side dry-run failed for mode $mode"
done

step "2/5 server mode: readiness, health, governor growth, PVC survival"
k rollout status "deployment/$release" --timeout=180s || fail "backend deployment not ready"
old="$(backend_pod)"
[[ -n "$old" ]] || fail "no backend pod found"
k exec "$old" -- /jobradar health || fail "health subcommand failed"
recorded="$(wait_usage 0)" || fail "no tick consumed quota"
k port-forward "svc/$release" 18080:8080 --address 127.0.0.1 >/dev/null 2>&1 &
pf_pid=$!
pf_ok=""
tries=0
while [[ "$tries" -lt 10 ]]; do
  if curl -fsS --max-time 5 http://127.0.0.1:18080/readyz >/dev/null 2>&1; then
    pf_ok=1
    break
  fi
  tries=$((tries + 1))
  sleep 1
done
kill "$pf_pid" >/dev/null 2>&1 || true
pf_pid=""
[[ -n "$pf_ok" ]] || fail "loopback port-forward /readyz failed"
k delete pod "$old" --wait=false || fail "pod delete failed"
new="$(wait_ready "$old")" || fail "replacement pod did not become ready"
[[ "$new" != "$old" ]] || fail "pod was not replaced"
wait_pod_gone "$old" || fail "the deleted pod $old did not terminate"
after="$(usage)"
if [[ -z "$after" ]] || [[ "$after" -lt "$recorded" ]]; then
  fail "usage $after lost state, expected at least $recorded"
fi
grown="$(wait_usage "$after")" || fail "usage did not grow past $after after recreation"
step "usage before=$recorded after=$after grown=$grown, state survived on the PVC"

step "3/5 NetworkPolicy enforcement and the metrics port"
helm upgrade "$release" "$chart" -n "$namespace" --reuse-values --set config.metrics.enabled=true --wait --timeout 3m || fail "helm upgrade with metrics failed"
k rollout status "deployment/$release" --timeout=180s || fail "backend not ready with metrics enabled"
k delete pod np-allowed np-denied --ignore-not-found --grace-period=1 >/dev/null 2>&1 || true
k delete job np-egress --ignore-not-found --cascade=foreground >/dev/null 2>&1 || true
create_probe_pod np-allowed "$access_key: $access_value"
create_probe_pod np-denied "probe: denied"
k create -f - >/dev/null <<EOF
apiVersion: batch/v1
kind: Job
metadata:
  name: np-egress
spec:
  backoffLimit: 0
  activeDeadlineSeconds: 600
  template:
    metadata:
      labels:
        app.kubernetes.io/name: jobradar42
        app.kubernetes.io/instance: $release
        app.kubernetes.io/component: backend
        $access_key: $access_value
    spec:
      restartPolicy: Never
      terminationGracePeriodSeconds: 1
      containers:
        - name: probe
          image: $probe_image
          command: ["sleep", "3600"]
          readinessProbe:
            httpGet:
              path: /readyz
              port: 8080
            periodSeconds: 5
            failureThreshold: 1
          resources:
            requests:
              cpu: 10m
              memory: 16Mi
            limits:
              cpu: 50m
              memory: 32Mi
EOF
for p in np-allowed np-denied; do
  k wait --for=condition=Ready "pod/$p" --timeout=120s || fail "probe pod $p not ready (image pull?)"
done
wait_running "batch.kubernetes.io/job-name=np-egress" || fail "egress probe pod not running (image pull?)"
egress_pod="$(k get pods -l batch.kubernetes.io/job-name=np-egress -o jsonpath='{.items[0].metadata.name}')"
probe_reaches np-allowed "http://$release:8080/readyz" ||
  fail "a pod carrying $access_key=$access_value cannot reach the backend Service"
probe_reaches np-denied "http://$release-mock:8081/healthz" ||
  fail "the unlabelled probe pod cannot reach the mock, so its exec path is broken"
if ! probe_blocked np-denied "http://$release:8080/readyz"; then
  fail "NetworkPolicy ingress is NOT enforced: an unlabelled pod reached the backend. The cluster CNI does not enforce NetworkPolicy (kind's kindnetd never does); scripts/k8s-up.sh installs Calico, so re-run it after scripts/k8s-down.sh"
fi
probe_reaches np-allowed "http://$release:9090/metrics" ||
  fail "a pod carrying $access_key=$access_value cannot scrape the metrics port"
scrape="$(k exec np-allowed -- wget -q -O - -T 5 "http://$release:9090/metrics")" || fail "the metrics scrape failed"
[[ "$scrape" == *jobradar_operating_mode* ]] || fail "the metrics scrape has no jobradar_operating_mode family"
if ! probe_blocked np-denied "http://$release:9090/metrics"; then
  fail "an unlabelled pod reached the metrics port"
fi
probe_reaches "$egress_pod" "http://$release-mock:8081/healthz" ||
  fail "a backend-labelled pod cannot reach the mock, so its allowed egress is broken"
if ! probe_blocked "$egress_pod" "http://$release:8080/readyz"; then
  fail "NetworkPolicy egress is NOT enforced: a backend-labelled pod reached a destination outside its egress allows"
fi
k exec "$egress_pod" -- nslookup kubernetes.default.svc.cluster.local >/dev/null ||
  fail "DNS egress is blocked for a backend-labelled pod"
k delete pod np-allowed np-denied --wait=false --grace-period=1 --ignore-not-found >/dev/null
k delete job np-egress --wait=false --ignore-not-found >/dev/null
wait_pod_gone np-allowed || true
wait_pod_gone np-denied || true
wait_pod_gone "$egress_pod" || true
step "NetworkPolicy ingress and egress enforced, metrics reachable only with the access label"

step "4/5 cronjob mode: a job completes and Forbid prevents overlap"
helm upgrade "$release" "$chart" -n "$namespace" --reuse-values --set mode=cronjob --set config.metrics.enabled=false --wait --timeout 3m || fail "helm upgrade to cronjob failed"
cp="$(k get cronjob "$release" -o jsonpath='{.spec.concurrencyPolicy}')"
[[ "$cp" = "Forbid" ]] || fail "concurrencyPolicy is $cp, expected Forbid"
bl="$(k get cronjob "$release" -o jsonpath='{.spec.jobTemplate.spec.backoffLimit}')"
[[ "$bl" = "0" ]] || fail "backoffLimit is $bl, expected 0"
ad="$(k get cronjob "$release" -o jsonpath='{.spec.jobTemplate.spec.activeDeadlineSeconds}')"
[[ "$ad" -lt 60 ]] || fail "activeDeadlineSeconds $ad is not below the 60s interval"
sd="$(k get cronjob "$release" -o jsonpath='{.spec.startingDeadlineSeconds}')"
[[ -n "$sd" ]] || fail "startingDeadlineSeconds is not set"
wait_job_succeeded || fail "no CronJob job completed"
step "a tick job completed; observing Forbid with a deliberately slow run"
k patch cronjob "$release" --type=json \
  -p '[{"op":"replace","path":"/spec/jobTemplate/spec/activeDeadlineSeconds","value":75},{"op":"replace","path":"/spec/jobTemplate/spec/template/spec/containers/0/args","value":["mock"]}]' >/dev/null || fail "patch cronjob failed"
slow_job=""
slow_pod=""
tries=0
while [[ "$tries" -lt 120 ]]; do
  candidate="$(k get pods -l "$backend_selector" --field-selector=status.phase=Running -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  if [[ -n "$candidate" ]]; then
    job="$(k get pod "$candidate" -o jsonpath='{.metadata.ownerReferences[0].name}' 2>/dev/null || true)"
    cmd="$(k get job "$job" -o jsonpath='{.spec.template.spec.containers[0].args[0]}' 2>/dev/null || true)"
    if [[ "$cmd" = "mock" ]]; then
      slow_job="$job"
      slow_pod="$candidate"
      break
    fi
  fi
  tries=$((tries + 1))
  sleep 1
done
[[ -n "$slow_job" ]] || fail "no scheduled job ran the patched slow command within 120s"
start_iso="$(k get job "$slow_job" -o jsonpath='{.status.startTime}')"
[[ -n "$start_iso" ]] || fail "slow job $slow_job has no startTime"
job_start="$(date -d "$start_iso" +%s)"
[[ "$(date +%s)" -lt "$((job_start + 45))" ]] || fail "the slow job pod started too late to observe a full schedule slot"
observe_until=$((job_start + 70))
initial_jobs="$(k get jobs -o jsonpath='{.items[*].metadata.name}' 2>/dev/null || true)"
max_active=0
while [[ "$(date +%s)" -lt "$observe_until" ]]; do
  active="$(count_words "$(k get pods -l "$backend_selector" --field-selector=status.phase=Running -o jsonpath='{.items[*].metadata.name}' 2>/dev/null || true)")"
  if [[ "$active" -gt "$max_active" ]]; then
    max_active="$active"
  fi
  sleep 2
done
final_jobs="$(k get jobs -o jsonpath='{.items[*].metadata.name}' 2>/dev/null || true)"
read -r -a before <<<"$initial_jobs"
read -r -a after <<<"$final_jobs"
for job in "${after[@]}"; do
  seen=""
  for old in "${before[@]}"; do
    if [[ "$old" = "$job" ]]; then
      seen=1
      break
    fi
  done
  [[ -n "$seen" ]] || fail "Forbid violated: job $job started while $slow_job was active"
done
[[ "$max_active" -le 1 ]] || fail "Forbid violated: $max_active job pods ran at once"
step "Forbid observed across a schedule slot: max concurrent job pods=$max_active, no new job while $slow_job ran"
k delete job "$slow_job" --ignore-not-found >/dev/null
wait_pod_gone "$slow_pod" || true

step "5/5 pod security: non-root 65532 and read-only root filesystem"
helm upgrade "$release" "$chart" -n "$namespace" --reuse-values --set mode=server --wait --timeout 3m || fail "helm upgrade to server failed"
k rollout status "deployment/$release" --timeout=180s || fail "backend not ready"
pod="$(backend_pod)"
[[ -n "$pod" ]] || fail "no backend pod"
uid="$(k get pod "$pod" -o jsonpath='{.spec.securityContext.runAsUser}')"
[[ "$uid" = "65532" ]] || fail "pod runAsUser is $uid, expected 65532"
nonroot="$(k get pod "$pod" -o jsonpath='{.spec.securityContext.runAsNonRoot}')"
[[ "$nonroot" = "true" ]] || fail "pod runAsNonRoot is $nonroot"
ro="$(k get pod "$pod" -o jsonpath='{.spec.containers[0].securityContext.readOnlyRootFilesystem}')"
[[ "$ro" = "true" ]] || fail "root filesystem is not read-only"
esc="$(k get pod "$pod" -o jsonpath='{.spec.containers[0].securityContext.allowPrivilegeEscalation}')"
[[ "$esc" = "false" ]] || fail "allowPrivilegeEscalation is $esc"
cap="$(k get pod "$pod" -o jsonpath='{.spec.containers[0].securityContext.capabilities.drop[0]}')"
[[ "$cap" = "ALL" ]] || fail "capabilities drop is $cap"
k exec "$pod" -- /jobradar health || fail "health failed under the restricted security context"
step "pod security ok: uid 65532, read-only root, capabilities dropped"

step "smoke ok"
