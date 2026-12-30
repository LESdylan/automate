#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tools="${TOOLS:-$root/.tools}"
bin="$tools/bin"

go_version=1.27.5
terraform_version=1.17.3
kind_version=0.33.0
golangci_version=2.16.0
govulncheck_version=1.11.0

case "$(uname -s)-$(uname -m)" in
  Linux-x86_64)
    arch=amd64
    go_sum=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91
    terraform_sum=c020da3e2b9e6ab1484119034bfe4233aa2b1669fc10e2455edded020ccd0510
    kind_sum=aee6151561422756b764a4ae28e7f44cda5af5a9eead3cc9985112b1de8d8e0d
    golangci_sum=9bb2f6f4a1d527a30f4dbf185efcb6435e86578f3bef62eb0a476467ca15e758
    ;;
  Linux-aarch64)
    arch=arm64
    go_sum=6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb
    terraform_sum=f776c79bfd8ab9c2ddef36a2a2c27b8b44f9cd0ab56f7e6ce1e39e5884a985db
    kind_sum=20022bee6cfcd5086cb7234d218e3454e6090022f2a8f55d1fa7fcf42c3867a2
    golangci_sum=528fd13315d32c624407cbd1f8e0193cbb469c3911ff5c998fbc5a40091e1066
    ;;
  *)
    echo "unsupported platform: $(uname -s)-$(uname -m)" >&2
    exit 1
    ;;
esac

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$bin"

fetch() {
  local url="$1" sum="$2" dest="$3"
  curl --proto '=https' --tlsv1.2 -fsSL --retry 3 --max-time 600 -o "$dest" "$url"
  echo "$sum  $dest" | sha256sum -c - >/dev/null
}

installed() {
  local tool="$1"
  [[ -f "$tools/.$tool" ]]
}

if ! installed "go-$go_version"; then
  fetch "https://go.dev/dl/go$go_version.linux-$arch.tar.gz" "$go_sum" "$tmp/go.tar.gz"
  rm -rf "$tools/go"
  tar -C "$tools" -xzf "$tmp/go.tar.gz"
  touch "$tools/.go-$go_version"
fi

if ! installed "golangci-$golangci_version"; then
  name="golangci-lint-$golangci_version-linux-$arch"
  fetch "https://github.com/golangci/golangci-lint/releases/download/v$golangci_version/$name.tar.gz" "$golangci_sum" "$tmp/golangci.tar.gz"
  tar -C "$tmp" -xzf "$tmp/golangci.tar.gz"
  install -m 0755 "$tmp/$name/golangci-lint" "$bin/golangci-lint"
  touch "$tools/.golangci-$golangci_version"
fi

if ! installed "terraform-$terraform_version"; then
  fetch "https://releases.hashicorp.com/terraform/$terraform_version/terraform_${terraform_version}_linux_$arch.zip" "$terraform_sum" "$tmp/terraform.zip"
  unzip -q -o "$tmp/terraform.zip" terraform -d "$tmp"
  install -m 0755 "$tmp/terraform" "$bin/terraform"
  touch "$tools/.terraform-$terraform_version"
fi

if ! installed "kind-$kind_version"; then
  fetch "https://github.com/kubernetes-sigs/kind/releases/download/v$kind_version/kind-linux-$arch" "$kind_sum" "$tmp/kind"
  install -m 0755 "$tmp/kind" "$bin/kind"
  touch "$tools/.kind-$kind_version"
fi

if ! installed "govulncheck-$govulncheck_version"; then
  GOBIN="$bin" "$tools/go/bin/go" install "golang.org/x/vuln/cmd/govulncheck@v$govulncheck_version"
  touch "$tools/.govulncheck-$govulncheck_version"
fi

echo "tools ready in $tools"
