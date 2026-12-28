# 0007 Lambda zip artifact and SSM parameters instead of ECR and Secrets Manager

## Status

Accepted

## Context

Lambda accepts a zip package up to 50 MB zipped and 250 MB unzipped, with memory between 128 and 10,240 MB (https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html). A container image would require a registry, and specification section 20 requires calculating registry storage and transfer costs before enabling images. Parameter Store standard parameters and standard-throughput API calls have "No additional charge" (https://aws.amazon.com/systems-manager/pricing/). No verified fact in `facts.md` establishes a free allowance for a secrets service or for a container registry, so neither is introduced.

## Decision

| Element | Value |
|---|---|
| Artifact | Zip containing a single `bootstrap` binary |
| Runtime | `provided.al2023`, arm64 |
| Memory | 256 MB |
| Timeout | 15 s, with a usable application deadline of `15 - 3 = 12 s` |
| Reserved concurrency | 1 when the account quota allows it |
| Async retries | 0 |
| Maximum event age | 60 s |
| Scheduler | EventBridge Scheduler `rate(1 minute)`, retry policy 0 attempts |
| Logs | CloudWatch log group, retention 7 days, JSON, one summary line per tick, no custom metrics, no dashboards |
| Secrets | SSM Parameter Store SecureString, created outside Terraform |
| Runtime access to secrets | The runtime role reads only its own parameters |

Reserved concurrency is free, is both a floor and a cap, and "You can reserve up to the Unreserved account concurrency value minus 100"; setting it to 0 throttles the function (https://docs.aws.amazon.com/lambda/latest/dg/configuration-concurrency.html). Because "New AWS accounts have reduced concurrency and memory quotas" (https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html), the reservation can be refused. The fallback is a database lease, no scheduler retries, a timeout shorter than the interval, and a free quota request.

## Consequences

| Effect | Detail |
|---|---|
| Positive | No registry to create, authenticate to, scan or pay for; the AWS artifact is a file produced by `go build` |
| Positive | Standard parameters cost nothing extra, and secrets created outside Terraform never enter Terraform state |
| Positive | A single static binary keeps the zip far below the 50 MB limit; the pure-Go SQLite driver avoids a C toolchain in the build |
| Positive | arm64 with 256 MB gives a worst case of `15 s x 0.25 GB = 3.75 GB-s` per invocation |
| Negative | Secret rotation is a runbook procedure, not a managed feature |
| Negative | Two artifact formats exist: a zip for AWS and a container image for Compose and Kubernetes, so the image scan applies only to the latter |
| Negative | Whether the Lambda allowance is shared between x86 and Arm is an unverified assumption; the budget is computed as if it were shared |
| Negative | The zip must be rebuilt for every deployment; there is no image layer cache to reuse |

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Container image on ECR | Adds registry storage and transfer whose cost is not established by any verified fact; specification section 20 requires that calculation before enabling it |
| A managed secrets service | Its cost is not established by any verified fact, while standard Parameter Store parameters are verified to have no additional charge |
| Secrets as Lambda environment variables | They become part of the function configuration, would be managed by Terraform and would therefore appear in state |
| A secrets file inside the zip | Puts credential material in a build artifact and in the repository's build context |
| Larger memory to shorten duration | GB-seconds scale with memory; `duration x memory` is the billed quantity, and 256 MB is the measured starting point |
| Provisioned concurrency | Prohibited by the cost policy; it bills continuously |
