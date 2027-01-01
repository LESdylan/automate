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
| Shared usage | `GetFreeTierUsage` and the billing console | Other workloads consume the same payer-wide allowances. Page through [GetFreeTierUsage](https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_freetier_GetFreeTierUsage.html) with `maxResults` 1 to 1,000 and `nextToken`. Calls are free of charge ([AWS announcement, 2023-11-26](https://aws.amazon.com/about-aws/whats-new/2023/11/aws-free-tier-usage-getfreetierusage-api)); freshness and coverage are Unverified assumption U |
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
  --name /jobradar/production/telegram-token \
  --type SecureString \
  --value '<the candidate bot token>'
```

| Variable | Meaning |
|---|---|
| `parameter_names` | Every parameter the runtime role may read |
| `telegram_token_param` | The parameter name passed to the function as `JOBRADAR_TELEGRAM_TOKEN_PARAM`; never a value |

A name with a path starts with a forward slash. Read on 2026-12-30: `GetParameter` answers a name
written `jobradar/production/telegram-token` with a `ValidationException`, and the same name with a
leading slash with `ParameterNotFound`. Terraform refuses a `telegram_token_param` that has a path and
no leading slash.

A SecureString under the default `aws/ssm` key costs one AWS KMS request each time it is decrypted.
The function reads the token once per execution environment, so one request per cold start. AWS KMS
includes 20,000 requests a month, and a request to an AWS managed key beyond that is charged
([AWS KMS pricing](https://aws.amazon.com/kms/pricing/)). A function that fails to start on every
tick would make 44,640 requests in a 31-day month, so a failing deployment is disabled, not left
running.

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
4. Copy `terraform.example.tfvars` to a gitignored `production.tfvars` and set real values:
   `account_id`, `region`, `name_prefix`, `table_name`, `package_path`, `parameter_names`,
   `telegram_token_param`, `budget_email`, `usage_limit`, `usage_unit`, `config`. Keep
   `offline=false`. Production refuses to plan unless `config` encodes JSON with
   `governor.require_snapshot` set to `true`, so the function never runs without provider usage
   data. The one exception is `free_plan=true`, described under
   [Free plan accounts](#free-plan-accounts).
5. Set `reserve_concurrency=true` only when unreserved − 100 ≥ 1. Otherwise keep the database
   lease, zero retries and the 15 s timeout shorter than the 60 s interval, and request a free
   quota increase.
6. `terraform init`, then `terraform plan -var-file=production.tfvars -out=plan`. Review the exact
   plan. The file is not named `terraform.tfvars` because Terraform would then load it into the
   offline plans of `make infra-policy` as well.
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

As built, a run that ends at the control step is not charged to the ledger: its reserved cost is
zero for every resource. Read on the first deployment, 2026-12-30: 24 such runs and the ordinary run
after them consumed 1,824 read units and 788 write units together, about 73 and 32 a run, and each
paused run was one invocation of about 0.35 s. At one run a minute a paused month is 44,640 invocations that the ledger does not
count. The first ordinary run after that stretch was charged all of it, exceeded its reservation and
made the governor pause with `reservation overrun for dynamodb_read_units`; the capacity meter is
now reset at the start of every run. A pause set that way is manual and ends only with `/resume`.

## Capacity per run

The table is provisioned at 10 read and 15 write units a second. A run reserves one minute of it:
600 read units and 900 write units. A run that uses more than it reserved makes the governor pause
with `reservation overrun for <resource>`, so every run has to stay inside those two figures.

| Rule | Where | Effect |
|---|---|---|
| The governor's accounting rows are read once per run | [ADR 0014](../adr/0014-accounting-rows-are-read-once-per-run-on-dynamodb.md) | An idle run stays under 40 read units on DynamoDB Local (test `TestDynamoDBSteadyRunReadsAccountingRowsOnce`) |
| Discovery stops once the run has used what the table provides during the run's own deadline: units per second × `tick.deadline`, 120 read and 180 write units in production | `runAllowance` in `internal/runtime/runtime.go` | A board that does not fit one run is continued by the next run; no posting is skipped or notified twice. A sync does not depend on burst capacity beyond one run |
| A throttled table ends discovery for the run and is not a source failure | `runSource` in `internal/application/discovery/discovery.go` | The source keeps its crash marker and stays due; the next run verifies and continues. No failure count, no backoff |
| The first unit of work of a source is always allowed | `claim` in `internal/application/discovery/discovery.go` | A source always advances by at least one posting a run |

A source whose sync is cut short is saved without its crash marker, without its HTTP cache and due
again at once, so the next run fetches the same listing and continues. A first sync stays a silent
baseline until the whole board is stored.

Measured on DynamoDB Local on 2027-01-01 (`make test-dynamodb`, test
`TestDynamoDBLargeBoardStaysInsideTheReservation`):

| Board | Runs to baseline | Heaviest run, read of 600 | Heaviest run, write of 900 |
|---|---|---|---|
| 80 postings | 9 | 140 | 80 |
| 300 postings | 34 | 140 | 80 |
| 80 stored, then 1 and 40 added | not applicable | 196 | 188 |
| 300 stored, then 1 and 40 added | not applicable | 180 | 160 |

The allowance was first 60% of the reservation (360 read, 540 write). Production showed on
2027-01-01 why that is too much:

| Time (UTC) | Board | Run | Result |
|---|---|---|---|
| 16:48 | 9 postings | 255 read, 325 write in the minute (CloudWatch) | 4 reads throttled; the run failed at its end |
| 20:16 | 17 postings | 200 read, 393 write, 5.2 s (run log) | 5 writes throttled; the source failed with `failure_kind: storage` and a 2 h backoff, baseline partial |
| 20:22 | 27 postings | 221 read, 435 write, 7.0 s (run log) | 5 writes throttled; same failure |

A posting cost about 20 write units there. The table delivers 15 write units a second, so a sync
that writes several hundred units in a few seconds lives on burst capacity, and the third refused
attempt of one write fails the sync. With the allowance above a run writes about 180 units, which
is about six new postings a run in production.

Burst capacity is not part of the budget. DynamoDB keeps up to 300 seconds of unused capacity and
may spend it on its own maintenance without notice
([AWS documentation](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/burst-adaptive-capacity.html)).
Two of three test reads of about 550 units each were refused part of the way on 2027-01-01.

### Known limit: an interrupted sync of a large board

A run that is killed in the middle of a sync (a timeout, a crash) leaves the crash marker on its
source. The next run then checks every unchanged posting of that board against its stored
membership, and that check is not cut short. Measured on DynamoDB Local before the per-run cache
existed, and not measured again since: 437 read units for 300 postings, 749 for 600. Above about
500 postings the recovery run can exceed the reservation, pause the governor, and do so again after
each `/resume`.

| Step | Action |
|---|---|
| 1 | `/sources`; the board to remove is the large one whose `last success` no longer advances (only a completed sync sets it, `internal/domain/scheduling/state.go`) |
| 2 | `/removecompany <provider> <token>`; a disabled source is never selected (`internal/domain/scheduling/select.go`) |
| 3 | `/resume` |

Until the closure of a membership is written before its job is expired, which removes the need
for that check, keep boards above about 500 postings out of production.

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

## Local emulation

The Lambda tick path is provable offline. DynamoDB Local stands in for the table, the mock stands in
for the boards and Telegram, and every AWS client used by a test or by the emulation profile is built
with an explicit endpoint. Nothing in this section reaches a real AWS account.

| Command | Effect | Network |
|---|---|---|
| `make lambda-zip` | Builds `cmd/lambda` for `linux/arm64` with `CGO_ENABLED=0` and `-trimpath` as `bootstrap`, then writes `build/bootstrap.zip` | None |
| `make test-dynamodb` | Runs `scripts/test-dynamodb.sh` (adapter contracts) and `scripts/test-dynamodb-runtime.sh` (runtime and `create-table`) | Local container only |
| `make emulation-smoke` | Runs `scripts/smoke-emulation.sh` | Local containers only |
| `make cost-estimate` | Runs `jobradar estimate -allow-over` on `configs/jobradar.aws.json` and prints scenarios A to D | None |

The target sets `ESTIMATE_ARGS ?= -allow-over`. Scenario D is above the cutoff by design, so a strict
default would make the report command fail on every run and hide the tables. `make cost-estimate
ESTIMATE_ARGS=` clears the flag and runs the same estimator in strict mode: the estimator exits 1
while any scenario is above its cutoff and the target fails. Run that before approving a coverage
change or a new deployment. The binary keeps the strict default: `jobradar estimate` without
`-allow-over` exits 1 for scenario D.

`scripts/test-dynamodb.sh` is unchanged and covers `internal/infrastructure/dynamodb`. The runtime test
lives in `internal/runtime`, so the target also runs `scripts/test-dynamodb-runtime.sh`. Both scripts
start the pinned image `amazon/dynamodb-local:3.3.2@sha256:6ada631ec7aa5fc83446855eb17233e3dad184fec47477e8140c6c569cfe0c86`,
export `DYNAMODB_ENDPOINT`, remove the container on exit, and fail if any test skipped. Without
`DYNAMODB_ENDPOINT` those tests skip and `make gate` still passes.

**Compose profile `aws-emulation`**

| Service | Role |
|---|---|
| `dynamodb-local` | The pinned DynamoDB Local image with `-inMemory -sharedDb`, published on `127.0.0.1:${JOBRADAR_DYNAMODB_PORT:-8000}` |
| `jobradar-aws-init` | One-shot `jobradar admin create-table`, `restart: "no"`, healthcheck disabled. The application waits for `service_completed_successfully` |
| `mock-aws` | `jobradar mock` for boards and Telegram |
| `jobradar-aws` | `jobradar serve` with `configs/jobradar.emulation.json`, driver `dynamodb`, endpoint `http://dynamodb-local:8000` |

`scripts/smoke-emulation.sh` checks, in order: the one-shot creates the table through the binary; ticks
consume quota; consumed read and write units are reported above zero; a restart keeps the ledger; pause
and resume work; one bounded tick summary carries the capacity units; the stack is always removed,
including on failure.

**Configuration**

| File | Use |
|---|---|
| `configs/jobradar.aws.json` | Reference deployment: driver `dynamodb`, table `jobradar`, region `us-east-1`, no endpoint, 10 RCU / 15 WCU, memory 256 MB, deadline 12 s, interval 1 m. The estimator reads this file |
| `configs/jobradar.emulation.json` | The compose profile: the same deployment with `storage.endpoint` and `aws.endpoint` set to `http://dynamodb-local:8000`, `aws.emulation` true, providers and Telegram pointed at `mock-aws`, interval 2 s |

| Setting | Meaning |
|---|---|
| `storage.driver` | `memory`, `sqlite` or `dynamodb` |
| `storage.table`, `storage.region` | Required for `dynamodb`. The region is a value, never a lookup |
| `storage.endpoint` | Optional custom endpoint. Required by `admin create-table`, which refuses to create a table anywhere else |
| `storage.read_units`, `storage.write_units` | Provisioned capacity, 10 and 15. `admin create-table` applies them |
| `aws.emulation` | Refused by validation when `aws.endpoint` is empty. Emulation clients use static dummy credentials and disable the instance-metadata client |
| `aws.memory_mb` | Configured Lambda memory, 256. Bounds are the documented 128 to 10,240 MB ([Lambda limits](https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html)) |
| `aws.free_tier` | `interval` (default `6h`), `max_pages`, `page_size` (1 to 1,000, the documented `maxResults` range of [GetFreeTierUsage](https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_freetier_GetFreeTierUsage.html)) and `mappings` |

Every AWS client is built with at most 3 attempts. Each service sits behind a small interface
(`client.API` shapes in `internal/infrastructure/aws/{ssm,freetier,schedule}`) with a fake in its tests.

**Lambda contract**

| Variable | Meaning |
|---|---|
| `JOBRADAR_CONFIG_JSON` | Non-secret configuration. Either the nested document used by `configs/*.json`, or a flat object of upper-snake override keys with string values, which is what Terraform's `map(string)` `config` variable can encode. Keys are the `JOBRADAR_` override suffixes, for example `STORAGE_DRIVER`, `TICK_INTERVAL`, `GOVERNOR_LIMITS` (a JSON string) |
| `JOBRADAR_TABLE` | Table name. Overrides the JSON document |
| `JOBRADAR_SCHEDULE_NAME` | Schedule the kill switch may disable |
| `JOBRADAR_TELEGRAM_TOKEN_PARAM` | SSM SecureString parameter name. Only the name is passed |

Cold start reads the configuration, reads the token once from the named parameter with decryption, and
builds the runtime once; later invocations reuse it. The handler requires the `dynamodb` driver. Each
invocation runs exactly one tick with a deadline of the invocation's remaining time minus 3 s, logs one
bounded JSON summary line, and returns nil for a governor refusal (`skipped_*`), so nothing retries. A
panic is recovered, logged without secrets, and returned as an error. The token is replaced by
`[redacted]` in every error and log line, and the error field is truncated to 160 bytes.

| Measured resource | Formula |
|---|---|
| `lambda_requests` | 1 per invocation |
| `lambda_gb_seconds` | `ceil(ceil(elapsed ms) × memory_mb ÷ 1,024,000)`, elapsed counted from the start of the invocation so cold-start time is included. The ledger stores whole units |
| `dynamodb_read_units`, `dynamodb_write_units` | `ceil` of the adapter `Meter` totals. The meter is read and reset when the tick measures its cost; capacity consumed after that point, such as the final commit, is measured at the next tick |
| Worst-case reservation | `lambda_requests` 1; `lambda_gb_seconds` `ceil(15 × 256 ÷ 1024) = 4`; `scheduler_invocations` 1; `dynamodb_read_units` `10 × 60 = 600`; `dynamodb_write_units` `15 × 60 = 900`, where 60 is `max(tick interval, 1 minute)` in seconds |

The governor pauses on any actual above its reservation, so the DynamoDB reservation covers one minute
of provisioned capacity rather than the average tick. The monthly counter limits in the reference
configuration are `10 × S = 26,784,000` read units and `15 × S = 40,176,000` write units with
`S = 2,678,400` seconds, alongside the Lambda and Scheduler allowances. HTTP requests, body bytes and
messages stay bounded per tick by the fetch engine, the 8 MB body cap and the message cap. Like the
existing configurations, the reference configuration reserves no monthly counter for them: a governed
resource reserved at zero pauses the first tick that consumes it.

**Free-tier usage and the kill switch**

`internal/infrastructure/aws/freetier` implements `application.UsageProvider`. It pages through
`GetFreeTierUsage` up to `max_pages`, maps rows by service, usage type and unit to governor resource
names through `aws.free_tier.mappings`, and returns actual, forecast and limits with the sample time.
Amounts are rounded up. Throttling, a missing row, conflicting limits or an exhausted page bound return
an error; the tick logs it and continues, and the governor applies its stale-data rules to the last
stored snapshot. At most one call per `interval` (default 6 h): the last sample time is the snapshot
already persisted in the governor state, so a cold start does not call again. The reference
configuration ships an empty mapping table because the real service, usage type and unit strings are
unknown until read from the account (Unverified assumption U). Fill the table from a real
`GetFreeTierUsage` response; every mapped resource needs a monthly governor limit.

A read on 2026-12-30 from an account on the credit-based Free plan, with no usage that month,
returned zero rows. Whether the API reports usage for an account on that plan is not yet known. With
`governor.require_snapshot` set and no stored snapshot for the current month, the governor is
paused with the reason `no usage snapshot for this month`: ordinary work is refused, and the control
step still runs from the emergency allocation, so Telegram is answered and the usage step keeps
asking for a snapshot, once per tick until one is accepted. Recovery after the first accepted snapshot
takes one level per 30 minutes.

The same holds at each month change, until `GetFreeTierUsage` reports rows for the new month. How long
that takes is part of Unverified assumption U.

Before the fix recorded in ADR 0013, a missing snapshot was an error: the function invoked that way
on 2026-12-30 ended with `missing or misdated snapshot` before it polled Telegram.

### Free plan accounts

An account on the AWS Free plan is not charged until it is upgraded (see
[Account checks before apply](#account-checks-before-apply)). For such an account only, set
`free_plan=true` and leave `governor.require_snapshot` `false`. The governor then enforces every
configured limit from its own ledger and does not wait for account-wide usage rows. The cost budget
and its alerts are unchanged.

Set `free_plan=false` and `governor.require_snapshot` `true` again before the account is upgraded to
a paid plan or the Free plan ends, and fill `aws.free_tier.mappings` first. The decision is recorded in
[ADR 0013](../adr/0013-local-accounting-while-the-account-is-on-the-aws-free-plan.md).

`internal/infrastructure/aws/schedule` exposes `Disable(ctx)` only. It reads the schedule and updates it
to `DISABLED`, preserving every other field, and does nothing when it is already disabled. The runtime
calls it once per persisted `system.paused` transition, keyed by the transition's idempotency key. There
is no `Enable`: re-enabling is the manual operator action in the emergency-stop procedure above.

**Packaging**

`make lambda-zip` writes `build/bootstrap.zip` with the entry `bootstrap`, a fixed timestamp of
1980-01-01 00:00:00, mode 0755 and deflate compression, so repeated builds of the same source produce
the same bytes. It fails and removes the archive above 50,000,000 bytes, a conservative reading of the
documented [50 MB zip limit](https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html).
The target writes `build/.gitignore` containing `*`, which keeps `build/` out of git without editing the
repository ignore file.

**Estimator**

`jobradar estimate` reads the deployment values from the configuration and the workload mixes from
[cost-model.md](../architecture/cost-model.md). `T = 31 × 24 × 60 = 44,640` at a 1 m interval,
`H = 744`, `S = 2,678,400`. Allowances for `lambda_requests`, `lambda_gb_seconds` and
`scheduler_invocations` come from the governor limits; the DynamoDB rate allowance of 25 RCU and 25 WCU
and the 5,000 MB log allowance are the documented constants
([DynamoDB](https://aws.amazon.com/dynamodb/pricing/provisioned/), [CloudWatch](https://aws.amazon.com/cloudwatch/pricing/)).
Required compute is `max(T × min(t, timeout) × memory, P ÷ 6 × memory)`, where `P` is monthly board
demand and 6 is three hosts at two requests per second. For the reference configuration:

| Scenario | Lambda requests | GB-s capped | GB-s required | Scheduler | RCU-hours | WCU-hours | Log bytes | Cutoff 90% |
|---|---|---|---|---|---|---|---|---|
| A | 44,640 (4.464%) | 27,900 | 27,900 (6.975%) | 44,640 (0.319%) | 7,440 (40%) | 11,160 (60%) | 17,856,000 (0.357%) | within |
| B | 44,640 | 55,800 | 55,800 (13.950%) | 44,640 | 7,440 | 11,160 | 17,856,000 | within |
| C | 44,640 | 111,600 | 111,600 (27.900%) | 44,640 | 7,440 | 11,160 | 17,856,000 | within |
| D | 44,640 | 167,400 | 420,050 (105.013%) | 44,640 | 7,440 | 11,160 | 17,856,000 | exceeded: compute 420,050 > 360,000 and source reads 26 RCU > 22.5 |

The cutoff is 90% of each allowance (`cutoff_basis_points`, default 9000). The checked quantities are
`lambda_requests`, required compute, `scheduler_invocations`, `max(provisioned RCU, required source
RCU)`, provisioned WCU and ingested log bytes. Only scenario D breaches them, on the two full-coverage
quantities; its capped deployment stays within. Without `-allow-over` the estimator prints the breach
and exits 1; with it, it prints the same tables and exits 0.

**Open assumptions for this section**

| ID | Status | Verification |
|---|---|---|
| Emulation | Unverified assumption | DynamoDB Local reports consumed capacity and conditional-write behaviour close enough to the service for offline proof. Confirm against the real table before relying on the measured units |
| Zip | Unverified assumption | The 50 MB zip limit is read as 50,000,000 bytes. Confirm the accepted byte count before uploading an artifact near the bound |
| U | Unverified assumption | The free-tier service, usage type and unit strings, coverage and data freshness; calls are free of charge ([AWS announcement, 2023-11-26](https://aws.amazon.com/about-aws/whats-new/2023/11/aws-free-tier-usage-getfreetierusage-api)). Fill `aws.free_tier.mappings` from a real response |
| L | Unverified assumption | The 400-byte summary estimate and suppression of platform log lines. Measure the emitted line size |

## Open assumptions

Every row is an Unverified assumption.

| ID | Assumption | Verification before relying on it |
|---|---|---|
| A | The reported legacy account cutoff 2025-07-15 and the target account's offer eligibility | Inspect plan type, creation date, service access and unused shared allowances |
| C | The reported initial concurrency of 10 and availability of a free quota increase | Check unreserved concurrency with `get-account-settings` |
| P | Whether x86 and Arm share the Lambda allowance and the applicable GB-second rates | Aggregate both conservatively |
| U | The coverage and freshness of `GetFreeTierUsage`; calls are free of charge ([AWS announcement, 2023-11-26](https://aws.amazon.com/about-aws/whats-new/2023/11/aws-free-tier-usage-getfreetierusage-api)) | Model a delay up to 24 h; omit Cost Explorer |
| N | The reported 100 GB monthly transfer-out allowance and actual traffic classifications | Do not rely on that allowance |
| L | JSON logging with system level WARN suppressing platform lines and the 400-byte summary estimate | Measure system logs and added log and API volume |
| X | IAM, OIDC, encryption, local and remote state, artifact storage, runner eligibility and ancillary costs | The baseline assumes zero additional charges; only [standard GitHub-hosted runners in public repositories](https://docs.github.com/en/billing/concepts/product-billing/github-actions) are assumed covered when eligible |
| Unit | The example `usage_unit` value `GB-Seconds` is the correct AWS Budgets usage unit for the monitored dimension | Confirm the unit and dimension against the account before apply |
| Usage budget | The usage-type filter of the usage budget is not verified against a real account, so `usage_budget_enabled` defaults to false | Confirm the usage type, unit and threshold in the account, then enable the budget in a reviewed change |
| Trust | The Scheduler trust conditions follow the EventBridge Scheduler confused-deputy page (`aws:SourceAccount` plus `aws:SourceArn` of the schedule group). The `<log-group-arn>:*` shape for log-stream permissions is not yet exercised | Confirm the function writes logs on its first invocation in a real account |
| Policy | The example deployment and plan policies in the environment roots are illustrative and scoped for offline validation | Review and supply the complete real policies through gitignored tfvars at apply time |
