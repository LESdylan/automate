#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

cluster="jobradar42"
namespace="jobradar42"
release="jobradar42"
chart="infra/kubernetes/helm/jobradar42"
image_tag="${IMAGE_TAG:-dev}"
calico_manifest="https://raw.githubusercontent.com/projectcalico/calico/v3.33.1/manifests/calico.yaml"
calico_sha256="3368e62807b949438842e31f46c9b6df741731b4c755d0a622dd062b2cb20495"
export IMAGE_TAG="$image_tag"

if [[ -n "${TOOLS:-}" ]] && [[ -x "$TOOLS/bin/kind" ]]; then
  kind="$TOOLS/bin/kind"
elif [[ -x "$root/.tools/bin/kind" ]]; then
  kind="$root/.tools/bin/kind"
else
  kind="kind"
fi

step() { printf '%s\n' "$*"; }
fail() { printf '%s\n' "$*" >&2; exit 1; }

step "1/7 kind cluster $cluster"
if "$kind" get clusters | grep -qx "$cluster"; then
  step "cluster $cluster already exists"
else
  "$kind" create cluster --name "$cluster" --config "$root/infra/kubernetes/kind/cluster.yaml" || fail "kind create cluster failed"
fi

step "2/7 Calico, a CNI that enforces NetworkPolicy"
if kubectl -n kube-system get daemonset kindnet >/dev/null 2>&1; then
  fail "cluster $cluster runs kindnetd, which does not enforce NetworkPolicy; run scripts/k8s-down.sh then scripts/k8s-up.sh"
fi
manifest="$(mktemp)"
curl --proto '=https' --tlsv1.2 -fsSL --retry 3 --max-time 120 -o "$manifest" "$calico_manifest" || fail "downloading the Calico manifest failed"
printf '%s  %s\n' "$calico_sha256" "$manifest" | sha256sum -c - >/dev/null || fail "the Calico manifest does not match its pinned checksum"
kubectl apply -f "$manifest" || fail "applying the Calico manifest failed"
rm -f "$manifest"
kubectl -n kube-system rollout status daemonset/calico-node --timeout=300s || fail "calico-node did not become ready"
kubectl wait --for=condition=Ready node --all --timeout=300s || fail "no node became Ready after the CNI install"

step "3/7 build image jobradar42:$image_tag"
make docker-build || fail "make docker-build failed"

step "4/7 load image into kind"
"$kind" load docker-image "jobradar42:$image_tag" --name "$cluster" || fail "kind load docker-image failed"

step "5/7 namespace and Telegram secret"
kubectl get namespace "$namespace" >/dev/null 2>&1 || kubectl create namespace "$namespace" || fail "namespace creation failed"
kubectl -n "$namespace" get secret jobradar-telegram >/dev/null 2>&1 ||
  kubectl -n "$namespace" create secret generic jobradar-telegram --from-literal=token=dev-token || fail "secret creation failed"

step "6/7 helm install server mode with the development mock"
mock_url="http://$release-mock:8081"
helm upgrade --install "$release" "$chart" \
  --namespace "$namespace" \
  --set mode=server \
  --set mock.enabled=true \
  --set image.tag="$image_tag" \
  --set config.providers.greenhouse="$mock_url" \
  --set config.providers.lever="$mock_url" \
  --set config.providers.ashby="$mock_url" \
  --set config.providers.allow_private_networks=true \
  --set config.telegram.api_base_url="$mock_url" \
  --set config.tick.interval=2s \
  --wait --timeout 5m || fail "helm install failed"

step "7/7 wait for readiness"
kubectl -n "$namespace" rollout status "deployment/$release-mock" --timeout=180s || fail "mock not ready"
kubectl -n "$namespace" rollout status "deployment/$release" --timeout=180s || fail "backend not ready"

step "k8s-up ok: release $release in namespace $namespace, server mode, mock enabled"
