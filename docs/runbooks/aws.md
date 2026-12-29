# AWS runbook

Deploy JobRadar42 to AWS with Terraform. The baseline is one arm64 Lambda invoked by one
EventBridge Scheduler schedule, one provisioned DynamoDB table, one dedicated log group, one
notification-only cost budget plus an optional usage budget, and GitHub OIDC deployment
identities. Everything validates offline; nothing in this repository talks to a real account
during validation.

**Apply and destroy are manual. They require the owner's explicit approval. No script in this
repository runs `terraform apply` or `terraform destroy`.** The scripts only format, validate,
plan offline, and check policy.

| Stage | Command | Touches a real account |
|---|---|---|
| Format | `make infra-fmt` | No |
| Validate | `make infra-validate` | No |
| Offline plan and policy | `make infra-policy` | No |
| Review, apply, verify, stop, destroy | Manual, owner-approved | Yes |

## Prerequisites

| Requirement | Needed for | Notes |
|---|---|---|
| Terraform 1.17.3 | Every Terraform command | On PATH from `.tools/bin`; `make init` installs it. Constraint `>= 1.17, < 2` |
| AWS provider 5.100.0 | Plan and apply | Pinned exactly; `.terraform.lock.hcl` is committed for both environments with `linux_amd64` and `linux_arm64` hashes |
| `jq` | `scripts/policy-check.sh`, `make infra-policy` | The policy check is `jq` only |
| `shellcheck` | Script hygiene | The three scripts are shellcheck-clean |
| `python3` | `scripts/infra-plan-offline.sh` | Builds the placeholder zip with the standard `zipfile` module |
| AWS CLI v2 | Manual account checks, apply, verification, stop | Used by the owner, never by the validation scripts |
| Network to the Terraform registry | `terraform init` | Provider download only. Offline plan makes no AWS network call |
| arm64 zip artifact | Apply | `cmd/lambda` built as `bootstrap`, runtime `provided.al2023`. Check 50 MB zipped and 250 MB unzipped against [Lambda limits](https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html) |

The account ID, Region and partition are variables, never data sources. With `offline=true` the
provider sets `skip_credentials_validation`, `skip_requesting_account_id`,
`skip_metadata_api_check` and `skip_region_validation`, so `terraform plan` succeeds with dummy
credentials and no AWS network access. `scripts/infra-plan-offline.sh` refuses to run when real
AWS credential variables are present in the environment.

| Environment | Root | Table protection | Default use |
|---|---|---|---|
| development | `infra/terraform/environments/development` | None | Offline validation with fixtures |
| production | `infra/terraform/environments/production` | `prevent_destroy` on the table | Separately approved account and Region |

The two roots are identical Terraform; they differ only by names and variable values.

## Account checks before apply

Run these read-only checks in the target account before anything is applied. Record the results.

| Check | How | Decision |
|---|---|---|
| Plan type | Billing console, account plan | The [Free plan](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier.html) prevents charges until upgrade, restricts some services and ends after at most six months or when credits run out; only Always Free offers are active. A Paid plan can bill beyond allowances and credits. There is no hard zero-cost cap on a Paid plan |
| Creation date | Billing console, account settings | Assess legacy versus credit-based eligibility. The reported cutoff 2025-07-15 is an Unverified assumption (A); confirm eligibility directly |
| Region | Confirm `var.region` | The DynamoDB allowance is per Region and per payer account. Two stacks in one Region share it |
| Concurrency quota | `aws lambda get-account-settings --region <region>` | Read `AccountLimit.TotalConcurrency` and `AccountUsage.UnreservedConcurrentExecutions`. Reserve one only when unreserved − 100 ≥ 1. [Reservation is free and is both a floor and a cap](https://docs.aws.amazon.com/lambda/latest/dg/configuration-concurrency.html). [New accounts may have reduced quotas](https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html) (Unverified assumption C) |
| Shared usage | `GetFreeTierUsage` and the billing console | Other workloads consume the same payer-wide allowances. Page through [GetFreeTierUsage](https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_freetier_GetFreeTierUsage.html) with `maxResults` 1 to 1,000 and `nextToken`. Freshness and price are Unverified assumption U |
| Free-tier headroom | Compute remaining units | Production alone leaves 25 − 10 = 15 RCU and 25 − 15 = 10 WCU for other tables. Development defaults to 5 RCU and 5 WCU, so both stacks need 10 + 5 = 15 RCU and 15 + 5 = 20 WCU, inside the 25 allowance. Two production-sized stacks would need 2 × 15 = 30 WCU, exceeding 25 by 5 WCU. The policy gate caps the sum across the plans it is given at 20 RCU and 20 WCU. Keep development offline by default |

Fixed monthly consumption for one active production deployment over 31 days, with T = 31 × 24 × 60 = 44,640
ticks and H = 31 × 24 = 744 hours. Share = modeled use ÷ allowance × 100%.

| Resource | Formula | Worst-case use | Allowance and source |
|---|---|---|---|
| Lambda requests | T × 1 | 44,640 | 1,000,000/month, 4.464% ([Lambda pricing](https://aws.amazon.com/lambda/pricing/)) |
| Lambda GB-s | T × 15 s × 0.25 GB | 167,400 | 400,000/month, 41.85% ([Lambda pricing](https://aws.amazon.com/lambda/pricing/)) |
| Scheduler invocations | T × 1 schedule × 1 attempt | 44,640 | 14,000,000/month, ≈0.319% ([EventBridge pricing](https://aws.amazon.com/eventbridge/pricing/)) |
| DynamoDB read | 10 RCU × H | 7,440 RCU-hours | 25 RCU, 10 ÷ 25 = 40% ([Provisioned pricing](https://aws.amazon.com/dynamodb/pricing/provisioned/)) |
| DynamoDB write | 15 WCU × H | 11,160 WCU-hours | 25 WCU, 15 ÷ 25 = 60% ([Provisioned pricing](https://aws.amazon.com/dynamodb/pricing/provisioned/)) |

Provisioned mode bills the capacity configured per hour, not what is consumed; on-demand is the
default mode and gets only the storage allowance
([capacity mode](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/capacity-mode.html)).
The table is explicitly `PROVISIONED`: production at 10 RCU and 15 WCU, development at 5 RCU and
5 WCU.

## Secret parameters out of band

Secrets live in SSM Parameter Store as standard SecureString parameters and are created outside
Terraform. There is no `aws_ssm_parameter` resource and no secret variable in this configuration.
Terraform passes parameter names only; the runtime role may read only the named parameter ARNs.
Standard parameters and standard-throughput calls carry
[no additional charge](https://aws.amazon.com/systems-manager/pricing/); use no advanced parameters
or higher-throughput calls.

The owner creates each parameter manually, for example:

```bash
aws ssm put-parameter \
  --region <region> \
  --name jobradar/production/telegram-token \
  --type SecureString \
  --value '<the candidate bot token>'
```

| Variable | Meaning |
|---|---|
| `parameter_names` | Every parameter the runtime role may read |
| `telegram_token_param` | The parameter name passed to the function as `JOBRADAR_TELEGRAM_TOKEN_PARAM`; never a value |

The function receives `JOBRADAR_CONFIG_JSON` (non-secret JSON built with `jsonencode`),
`JOBRADAR_TABLE`, `JOBRADAR_SCHEDULE_NAME` and `JOBRADAR_TELEGRAM_TOKEN_PARAM`. No secret value is
placed in an environment variable, an output, or a committed file.

## Plan review

```mermaid
flowchart TD
    A[make infra-fmt] --> B[make infra-validate]
    B --> C[make infra-policy]
    C --> D[Owner reviews the exact plan]
    D --> E[Manual terraform apply]
    E --> F[Verification]
```

| Command | Effect |
|---|---|
| `make infra-fmt` | `terraform fmt -recursive infra/terraform` |
| `make infra-validate` | `terraform fmt -check -recursive`, then per environment `init -backend=false -lockfile=readonly` and `validate` |
| `make infra-policy` | Offline plan for both environments, policy check on both, then every fixture in `tests/policy/plans/bad/` must be rejected with the message in `expected.txt` |
| `scripts/infra-plan-offline.sh <environment> <out.json>` | One offline plan as JSON. Builds a placeholder zip, plans with `offline=true` and dummy credentials, writes `terraform show -json`, removes the binary plan. Never applies or destroys |
| `scripts/policy-check.sh <plan.json>...` | `jq` policy check; exit 1 with one line per violation |

The policy check denies by default. It rejects EKS, NAT gateways, Elastic IPs, RDS, load balancers
and any unlisted type; any delete or replace; DynamoDB that is not provisioned, reads above 10,
writes above 15, or has an index, stream, replica, point-in-time recovery, autoscaling target or
policy; Lambda that is not arm64, memory above 256, timeout above 15, provisioned concurrency, a
function URL, a VPC configuration, async retries above zero, or ephemeral storage above 512; more
than one schedule, a rate faster than one minute, scheduler retries above zero; log groups without
retention or above 7 days; custom metrics, dashboards, alarms; budget actions and more than two
budgets; IAM statements with a wildcard action or resource outside the documented exceptions; and
any value the check needs that is unknown at plan time.

The documented IAM exceptions are `freetier:GetFreeTierUsage`, which does not support
resource-level permissions, and the log-stream pair on a log-group ARN ending in `:*`; see
[IAM](#iam). Every other statement uses exact resource ARNs and exact actions. The runtime role has
no `Scan`, no table administration, no provisioning permission and no self-invocation; it may read
and update only its own schedule and pass only the scheduler role to the scheduler service.

Review the exact plan against payer-wide headroom and current pricing before any real apply. Do
not trust estimated plan costs alone. Recheck emergency state before enabling a schedule.

## IAM

Roles and their policies are created and changed only by the owner's manual apply. The CI
deployment role holds no IAM write action, so **a CI apply that touches IAM fails by design**.
That failure is not a defect to work around: apply the role change manually, then re-run the CI
apply for the remaining resources.

| Role | Assumed by | Trust condition | Permissions |
|---|---|---|---|
| runtime | `lambda.amazonaws.com` | none: the Lambda execution-role documentation shows no trust condition, and an unsupported one would stop the function from starting | table items, the named SSM parameters, log streams, `freetier:GetFreeTierUsage`, read and update of its own schedule, `iam:PassRole` of the scheduler role |
| scheduler | `scheduler.amazonaws.com` | `aws:SourceAccount` = `<account-id>` and `aws:SourceArn` = `arn:<partition>:scheduler:<region>:<account-id>:schedule-group/<group>` | `lambda:InvokeFunction` on the one function |
| deploy | GitHub OIDC | `sub` = `repo:<owner>/<repo>:environment:<environment>` | stack resource writes, IAM reads only, `iam:PassRole` conditioned on `iam:PassedToService` |
| plan | GitHub OIDC | `sub` = `repo:<owner>/<repo>:ref:refs/heads/main` or `repo:<owner>/<repo>:pull_request` | read-only |

The development root passes `environment = "development"`, so its deploy role never trusts the
`production` GitHub environment. The plan role accepts only the two exact `sub` values above; a
branch or tag ref other than `main` cannot assume it.

| Deploy role IAM actions | State |
|---|---|
| `iam:CreateRole`, `iam:DeleteRole`, `iam:PutRolePolicy`, `iam:DeleteRolePolicy`, `iam:TagRole`, `iam:UntagRole` | Removed. A role that can rewrite the runtime role can ship code that uses it |
| `iam:GetRole`, `iam:GetRolePolicy`, `iam:ListRolePolicies`, `iam:ListAttachedRolePolicies` | Kept. Terraform needs them to refresh |
| `iam:PassRole` | Kept, only with `iam:PassedToService` equal to `lambda.amazonaws.com` or `scheduler.amazonaws.com` |

Log streams are separate resources from the log group: `logs:CreateLogStream` and
`logs:PutLogEvents` are granted on `<log-group-arn>:*`, never on the bare log-group ARN.

The policy gate rejects the following in any policy in the plan, including trust policies:

| Rejected | Reason |
|---|---|
| `managed_policy_arns` and any policy attachment resource | A managed policy escapes the reviewed inline document |
| `inline_policy` blocks | Permissions must stay in the one reviewed `aws_iam_role_policy` |
| `Principal` `"*"` or `{"AWS":"*"}` | Any principal could assume the role |
| `NotAction`, `NotResource`, `NotPrincipal` | A negated statement grants everything except a list |
| `iam:Create*`, `iam:Put*`, `iam:Attach*`, `iam:Delete*`, `iam:Update*`, `iam:Tag*`, `iam:Untag*` | IAM writes belong to the owner's manual apply |
| `iam:PassRole` without an `iam:PassedToService` condition | An unconditioned pass-role lets any service assume the role |
| A wildcard resource outside the two exceptions | Exact ARNs only |

The two wildcard-resource exceptions are `freetier:GetFreeTierUsage`, and a statement whose only
actions are `logs:CreateLogStream` and `logs:PutLogEvents` on a log-group ARN ending in `:*`.

## Apply

Manual. Requires the owner's explicit approval. No script here runs apply.

1. Complete the account checks above and record the results.
2. Create the secret parameters out of band.
3. Build the arm64 artifact and check it against the zip limits.
4. Copy `terraform.example.tfvars` to a gitignored `terraform.tfvars` and set real values:
   `account_id`, `region`, `name_prefix`, `table_name`, `package_path`, `parameter_names`,
   `telegram_token_param`, `budget_email`, `usage_limit`, `usage_unit`, `config`. Keep
   `offline=false`. Production refuses to plan unless `config` encodes JSON with
   `governor.require_snapshot` set to `true`, so the function never runs without provider usage
   data.
5. Set `reserve_concurrency=true` only when unreserved − 100 ≥ 1. Otherwise keep the database
   lease, zero retries and the 15 s timeout shorter than the 60 s interval, and request a free
   quota increase.
6. `terraform init`, then `terraform plan -out=plan`. Review the exact plan.
7. Gate the real plan before apply:

   ```bash
   terraform show -json plan > plan.json
   scripts/policy-check.sh plan.json
   ```

   **Apply is forbidden unless this exits 0.** The gate reads the same JSON the reviewer reads, so
   it checks the values that will actually be created, not the offline fixture plans. When several
   environments share one account and Region, pass every plan JSON in one invocation: the gate then
   also caps the summed provisioned capacity at 20 RCU and 20 WCU.
8. With approval, `terraform apply plan`. An apply that creates or changes an IAM role or policy
   fails with the CI deploy role; see [IAM](#iam).
9. Keep `schedule_enabled=false` until verification passes; enable the schedule only after a
   reviewed recovery check.

| Gate check | Rejected when |
|---|---|
| Plan shape | the file is empty, `{}`, or `resource_changes` is missing, not an array, or empty |
| Cardinality | more than one function, log group, schedule or table; a function without exactly one event invoke config |
| Retries and event age | a schedule or async configuration without an explicit 0 retries, or with an event age above 60 s. Missing is not zero |
| Schedule target | the target ARN is not the plan's own function ARN, including any `aws-sdk:` universal target |
| Table shape | keys other than `PK` (hash) and `SK` (range), a TTL attribute other than `ttl`, a table class other than `STANDARD` |
| Risky attributes | a customer KMS key on the table, function or log group; X-Ray `Active`; a dead-letter config or async destination; reserved concurrency above 1; a cost budget limit above USD 5; a budget with actions |
| IAM | any rule in [IAM](#iam) |
| Combined capacity | the plans passed in one invocation sum to more than 20 RCU or more than 20 WCU |

The cost budget is USD 1 per month with two notifications: ACTUAL above 1% of the limit
(1 × 0.01 = USD 0.01) and FORECASTED above 100% of the limit (USD 1). The usage budget is optional
and disabled by default (`usage_budget_enabled = false`) because its usage-type filter is not
verified against a real account; see Open assumptions. When it is enabled, its threshold is
`usage_limit × cutoff`; with the default cutoff 0.9 and a reviewed allowance of 400,000 GB-s the
threshold is 400,000 × 0.9 = 360,000. Both budgets are notification-only, with zero actions
([Budgets pricing](https://aws.amazon.com/aws-cost-management/aws-budgets/pricing/)). Billing data
updates at least daily
([budgets best practices](https://docs.aws.amazon.com/cost-management/latest/userguide/budgets-best-practices.html)),
so an alert can follow a charge; independent enforcement is the resource governor.

## Verification

| Check | Command or signal | Expected |
|---|---|---|
| Function | `aws lambda get-function --function-name <name>` | arm64, `provided.al2023`, 256 MB, 15 s |
| Concurrency | `aws lambda get-function-concurrency --function-name <name>` | 1 when reserved, otherwise unreserved |
| Async config | `aws lambda get-function-event-invoke-config --function-name <name>` | 0 retries, 60 s event age |
| Schedule | `aws scheduler get-schedule --name <name>` | `rate(1 minute)`, 0 retries, approved state |
| Table | `aws dynamodb describe-table --table-name <name>` | PROVISIONED, 10 RCU and 15 WCU in production or 5 RCU and 5 WCU in development, no index, TTL on |
| Log group | `aws logs describe-log-groups --log-group-name-prefix /aws/lambda/<name>` | retention 7 days |
| Budgets | `aws budgets describe-budgets --account-id <account>` | the cost budget with ACTUAL and FORECASTED notifications, the usage budget only when enabled, no actions |
| Control tick | `/health` and `/budget` | readable ledger, one lease holder, next ledger entry present |

Confirm budget recipients and delivery before enablement. Verify the schedule is in the approved
state and that emergency disablement still works.

## Emergency stop

1. `/pause` persists reason, actor and time in `SYS/STATE` and blocks ordinary reservations. A
   paused tick still polls Telegram so `/resume` works.
2. For a hard stop, disable the schedule. The runtime role holds `scheduler:UpdateSchedule` on its
   own schedule for this. Manually: `aws scheduler update-schedule --name <name> --state DISABLED
   --schedule-expression 'rate(1 minute)' --flexible-time-window Mode=OFF --target <target>`.
   Verify it is disabled.
3. If disabling fails, [set reserved concurrency to zero](https://docs.aws.amazon.com/lambda/latest/dg/configuration-concurrency.html)
   to throttle the function: `aws lambda put-function-concurrency --function-name <name>
   --reserved-concurrent-executions 0`.
4. Recovery is manual. Restore any throttled concurrency, re-enable the schedule through the CLI
   or console with discovery still paused, resolve the cause, restore a readable ledger, then
   `/resume`. Recover one level at a time after 30 minutes of validated margin.

While the schedule stays enabled, fund only bounded control polling and recovery from the
emergency allocation (the band from 90% to 95%). Keep paused while quota data is unreliable.

## Destroy

Manual. Requires the owner's explicit approval. No script here runs destroy.

The production table carries `prevent_destroy`, so `terraform destroy` stops at the table. Removing
that protection is a reviewed change, not a shortcut. Destroy removes the function, schedule,
roles, log group, budgets and table; stored data is lost. A stopped schedule does not remove stored
data, and provisioned capacity persists until the table is deleted. The SSM parameters are out of
band and are not destroyed by Terraform; delete them separately if intended.

## State file handling

Local state is the default. Treat state, backups, saved plans, credentials and sensitive variables
as sensitive even when Terraform masks display values; marking a variable sensitive does not remove
it from state.

| Option | Security and collaboration | Cost |
|---|---|---|
| Local default | Separate protected, encrypted state and backups per environment. Restrict access to the operator and serialize changes. Keep state, backups, plans and sensitive variables out of version control and CI artifacts | No hosted state in the baseline |
| S3 alternative | Requires an ADR covering access, encryption, version recovery, locking and shared operator procedures | Unverified assumption X; review storage, requests and transfer first |
| HCP Terraform alternative | Requires an ADR covering workspace access, collaboration, secret handling and recovery | Unverified assumption X; verify plan eligibility and cost first |

`.gitignore` excludes `.terraform/`, `*.tfstate`, `*.tfstate.*`, `*.tfvars` (except
`*.example.tfvars`), override files, CLI config and the `.plans/` output directory. The committed
`.terraform.lock.hcl` is not ignored.

## Open assumptions

Every row is an Unverified assumption.

| ID | Assumption | Verification before relying on it |
|---|---|---|
| A | The reported legacy account cutoff 2025-07-15 and the target account's offer eligibility | Inspect plan type, creation date, service access and unused shared allowances |
| C | The reported initial concurrency of 10 and availability of a free quota increase | Check unreserved concurrency with `get-account-settings` |
| P | Whether x86 and Arm share the Lambda allowance and the applicable GB-second rates | Aggregate both conservatively |
| U | Whether `GetFreeTierUsage` calls are free, their coverage and freshness | Model a delay up to 24 h; omit Cost Explorer |
| N | The reported 100 GB monthly transfer-out allowance and actual traffic classifications | Do not rely on that allowance |
| L | JSON logging with system level WARN suppressing platform lines and the 400-byte summary estimate | Measure system logs and added log and API volume |
| X | IAM, OIDC, encryption, local and remote state, artifact storage, runner eligibility and ancillary costs | The baseline assumes zero additional charges; only [standard GitHub-hosted runners in public repositories](https://docs.github.com/en/billing/concepts/product-billing/github-actions) are assumed covered when eligible |
| Unit | The example `usage_unit` value `GB-Seconds` is the correct AWS Budgets usage unit for the monitored dimension | Confirm the unit and dimension against the account before apply |
| Usage budget | The usage-type filter of the usage budget is not verified against a real account, so `usage_budget_enabled` defaults to false | Confirm the usage type, unit and threshold in the account, then enable the budget in a reviewed change |
| Trust | The Scheduler trust conditions follow the EventBridge Scheduler confused-deputy page (`aws:SourceAccount` plus `aws:SourceArn` of the schedule group). The `<log-group-arn>:*` shape for log-stream permissions is not yet exercised | Confirm the function writes logs on its first invocation in a real account |
| Policy | The example deployment and plan policies in the environment roots are illustrative and scoped for offline validation | Review and supply the complete real policies through gitignored tfvars at apply time |
