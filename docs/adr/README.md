# Architecture Decision Records

## Architecture Decision Records

Each record states one binding decision, the context that forced it, its consequences and the alternatives that were rejected. Status is `Accepted` for all records below. Where a record and `spec.md` differ, the record wins.

| Record | Title | Status |
|---|---|---|
| [0001](0001-modular-monolith-in-go-with-hexagonal-boundaries.md) | Modular monolith in Go with hexagonal boundaries | Accepted |
| [0002](0002-one-bounded-tick-use-case-shared-by-every-runtime.md) | One bounded tick use case shared by every runtime | Accepted |
| [0003](0003-dynamodb-single-table-fixed-provisioned-capacity-no-secondary-index.md) | DynamoDB single table with fixed provisioned capacity and no secondary index | Accepted |
| [0004](0004-independent-resource-governor-with-pessimistic-reservations.md) | Independent resource governor with pessimistic reservations | Accepted |
| [0005](0005-telegram-by-polling-inside-the-tick.md) | Telegram by polling inside the tick | Accepted |
| [0006](0006-sources-are-provider-and-token-pairs-not-arbitrary-urls.md) | Sources are provider and token pairs, not arbitrary URLs | Accepted |
| [0007](0007-lambda-zip-artifact-and-ssm-parameters-instead-of-ecr-and-secrets-manager.md) | Lambda zip artifact and SSM parameters instead of ECR and Secrets Manager | Accepted |
| [0008](0008-local-terraform-state-by-default.md) | Local Terraform state by default | Accepted |
| [0009](0009-n8n-as-an-optional-pull-based-consumer.md) | n8n as an optional pull-based consumer | Accepted |
| [0010](0010-no-comments-in-source-files.md) | No comments in source files | Accepted |
| [0011](0011-pure-go-sqlite-driver.md) | Pure-Go SQLite driver | Accepted |
| [0012](0012-infrastructure-policy-checks-with-jq-over-the-plan-json.md) | Infrastructure policy checks with jq over the plan JSON | Accepted |
| [0013](0013-local-accounting-while-the-account-is-on-the-aws-free-plan.md) | Local accounting while the account is on the AWS Free plan | Accepted |
| [0014](0014-accounting-rows-are-read-once-per-run-on-dynamodb.md) | Accounting rows are read once per run on DynamoDB | Accepted |
