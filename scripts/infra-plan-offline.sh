#!/usr/bin/env bash
set -euo pipefail

if [[ "$#" -ne 2 ]]; then
  printf 'usage: %s <environment> <out.json>\n' "${BASH_SOURCE[0]}" >&2
  exit 2
fi

environment="$1"
out="$2"

case "$environment" in
  development | production) ;;
  *)
    printf 'unknown environment: %s\n' "$environment" >&2
    exit 2
    ;;
esac

for credential in AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_SESSION_TOKEN AWS_SECURITY_TOKEN AWS_PROFILE AWS_DEFAULT_PROFILE AWS_SHARED_CREDENTIALS_FILE AWS_CONFIG_FILE AWS_CONTAINER_CREDENTIALS_RELATIVE_URI AWS_CONTAINER_CREDENTIALS_FULL_URI AWS_WEB_IDENTITY_TOKEN_FILE AWS_ROLE_ARN; do
  if [[ -n "${!credential:-}" ]]; then
    printf 'refusing to plan offline: AWS credential variable %s is set\n' "$credential" >&2
    exit 1
  fi
done

cd "$(dirname "${BASH_SOURCE[0]}")/.."
dir="infra/terraform/environments/$environment"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

python3 - "$tmp/bootstrap.zip" <<'PY'
import sys
import zipfile

with zipfile.ZipFile(sys.argv[1], "w", zipfile.ZIP_DEFLATED) as archive:
    archive.writestr("bootstrap", "#!/usr/bin/env bash\nexit 0\n")
PY

prevent_destroy=false
if [[ "$environment" = production ]]; then
  prevent_destroy=true
fi

mkdir -p "$(dirname "$out")"

export AWS_ACCESS_KEY_ID=mock
export AWS_SECRET_ACCESS_KEY=mock
export AWS_DEFAULT_REGION=us-east-1
export CHECKPOINT_DISABLE=1

terraform -chdir="$dir" init -backend=false -input=false -lockfile=readonly

terraform -chdir="$dir" plan -input=false -refresh=false -lock=false \
  -state="$tmp/terraform.tfstate" \
  -var offline=true \
  -var account_id=000000000000 \
  -var region=us-east-1 \
  -var "name_prefix=jobradar-$environment" \
  -var "table_name=jobradar-$environment" \
  -var "package_path=$tmp/bootstrap.zip" \
  -var "parameter_names=[\"/jobradar/$environment/telegram-token\"]" \
  -var "telegram_token_param=/jobradar/$environment/telegram-token" \
  -var budget_email=alerts@example.com \
  -var usage_limit=400000 \
  -var usage_unit=GB-Seconds \
  -var 'config={"governor":{"require_snapshot":true}}' \
  -var "prevent_destroy_table=$prevent_destroy" \
  -out "$tmp/plan.binary"

terraform -chdir="$dir" show -json "$tmp/plan.binary" > "$out"
rm -f "$tmp/plan.binary"
