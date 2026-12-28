# 0008 Local Terraform state by default

## Status

Accepted

## Context

Terraform state records every attribute of every managed resource, including values marked sensitive. Specification section 22 states plainly that marking a variable sensitive does not remove it from state, and forbids committing state files, backups, credentials or sensitive variable values. No verified fact in `facts.md` establishes a free allowance for a remote-state backend or for a hosted Terraform service. The MVP has one operator and one environment of record.

## Decision

Local state by default, with the following rules.

| Rule | Detail |
|---|---|
| Location | A local file under `infra/terraform/environments/<env>/`, outside version control |
| Ignore rules | State files, state backups, credential files and local variable files are ignored |
| Secrets | Created outside Terraform as SSM SecureString, so no secret value is ever written to state |
| Artifacts | State is never uploaded as a CI artifact and never copied into an image |
| Providers | Provider versions pinned, `.terraform.lock.hcl` committed |
| Review | Every plan is reviewed; policy checks run over the plan JSON before any apply |
| Pull requests | Validation and policy checks only; no real cloud resources, no production state in the pull-request context |
| Approval | `apply`, `destroy`, limit increases and changes to financial safety controls require human approval through a protected environment |

Migration paths, documented but not enabled:

| Backend | Security | Collaboration | Cost |
|---|---|---|---|
| S3 | Server-side encryption and bucket policy are available; the state is still a single readable object for anyone with read access | Needs a locking mechanism; a DynamoDB lock table would draw from the same 25 RCU / 25 WCU regional allowance as the application table | Storage and request costs are not established by any verified fact and must be calculated before adoption |
| HCP Terraform | Managed access control and state history | Built-in locking and runs | A hosted service whose allowance is not established by any verified fact |

## Consequences

| Effect | Detail |
|---|---|
| Positive | No additional service, no additional credential and no additional cost line |
| Positive | Because secrets are created outside Terraform, the state file holds identifiers and configuration, not credential material |
| Positive | The pull-request pipeline never needs the production state, so a fork cannot read it |
| Negative | No locking beyond a single operator; two concurrent applies can corrupt state |
| Negative | Loss of the file means loss of the mapping to real resources; a backup procedure is part of the runbook |
| Negative | Collaboration requires a migration, which is a deliberate later decision rather than an accident |
| Negative | Policy checks in pull requests run against fixture plan JSON, so they prove the rules, not the current account's plan; the real plan is checked again in the protected deployment job |

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| S3 backend from the start | Adds a bucket, a locking mechanism and an unverified cost line before there is a second operator |
| HCP Terraform from the start | A hosted dependency with an unverified allowance, for a single-operator MVP |
| Committing state to the repository | Publishes every managed attribute; explicitly forbidden |
| Marking variables sensitive and relying on that | Does not remove values from state |
| Storing state as a CI artifact | Copies the state into a system with a wider read audience and a retention policy the project does not control |
| No state at all | Terraform requires state to compute a plan |
