#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

terraform fmt -check -recursive infra/terraform

for environment in development production; do
  dir="infra/terraform/environments/$environment"
  terraform -chdir="$dir" init -backend=false -input=false -lockfile=readonly
  terraform -chdir="$dir" validate
done
