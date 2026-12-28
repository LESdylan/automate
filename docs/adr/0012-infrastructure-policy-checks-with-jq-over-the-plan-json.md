# 0012 Infrastructure policy checks with jq over the plan JSON

## Status

Accepted

## Context

Specification sections 22 and 27 prohibit a specific list of resources and settings, and require policy checks that reject them before an apply. Terraform can emit its plan as JSON, which is a stable, queryable document. The pinned toolchain in `scripts/bootstrap-tools.sh` currently verifies and installs Go 1.27.5, golangci-lint 2.16.0, Terraform 1.17.3 and kind 0.33.0 by SHA-256; adding a policy engine would add another binary, another distribution channel and another policy language to that list. Specification section 22 also warns against blindly trusting estimated plan costs.

## Decision

Policy checks are `jq` assertions over the plan JSON produced by `terraform show -json`. They fail closed: a parse error, a missing field or an unexpected resource type is a failure, not a pass.

| Rule | Assertion |
|---|---|
| Approved resource types only | Every `resource_changes[].type` is in the approved list; anything else fails |
| Prohibited resources | `aws_eks_cluster`, NAT gateways, Elastic IPs, managed relational databases, load balancers are rejected |
| Lambda | `architectures` is arm64, `memory_size` is 256, `timeout` is 15, `reserved_concurrent_executions` is 1 when set, async retries 0, maximum event age 60 s, no provisioned concurrency |
| DynamoDB | `billing_mode` is `PROVISIONED`, read capacity 10, write capacity 15, no `global_secondary_index`, no `local_secondary_index`, no stream, no point-in-time recovery, no replica |
| Scheduler | `rate(1 minute)`, retry policy 0 attempts |
| Logs | Retention 7 days, no custom metric filters |
| Budgets | Notification only, no actions |
| IAM | No IAM user access keys; runtime and deployment roles are distinct; the runtime role has no infrastructure-creation permission |
| Secrets | No secret value is managed by Terraform; parameters are referenced, not created with a value |

Where the checks run:

| Context | Input | Purpose |
|---|---|---|
| Pull request | Committed fixture plans under `tests/fixtures/`, one accepted and one rejected per rule | Proves the rules themselves; needs no cloud credentials and no production state |
| Protected deployment job | The real plan for the environment | Proves the actual change; a failure blocks the apply |

`jq` must be added to `scripts/bootstrap-tools.sh` with a pinned version and a verified SHA-256, in the same way as the four tools already pinned there.

## Consequences

| Effect | Detail |
|---|---|
| Positive | No new policy language and no new runtime; the checks are readable expressions next to the fixtures they are tested against |
| Positive | The rules are testable in a pull request without cloud credentials, so a fork can run them |
| Positive | Fail-closed behaviour means a new resource type is rejected by default, which is the correct default for a cost policy |
| Negative | `jq` is not yet in the pinned toolchain; adding it is a required change to `scripts/bootstrap-tools.sh` |
| Negative | Expressions over a flat document cannot express graph-level invariants across resources; the approved-type list is the compensating control |
| Negative | Plan JSON can contain sensitive values, so it is never uploaded as an artifact and never printed in full to a log |
| Negative | Policy checks are not a cost estimate; the governor, the capacity formulas and the official price pages remain the cost authority |

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| A dedicated policy engine | Adds a binary, a distribution to pin and a policy language to learn, for a deny-list that a handful of assertions express |
| A hosted policy service | Ties the gate to a service with an unverified allowance and an external dependency |
| Manual plan review only | Review misses drift under time pressure; the check is mechanical and repeatable |
| Terraform `precondition` blocks alone | They cover only what the author remembered and can be edited in the same pull request that introduces the violation |
| Estimated-cost tooling as the gate | Specification section 22 explicitly warns against trusting estimated plan costs |
| Deny-list only, without an approved-type list | A new billable resource type that nobody listed would pass silently |
