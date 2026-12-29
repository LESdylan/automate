# 0011 Pure-Go SQLite driver

## Status

Accepted

Status update 2026-12-29: PostgreSQL is available as the optional [`extended` Compose profile](../runbooks/local.md#compose-profiles); SQLite stays the default there.

## Context

Local development and container deployments need a persistence adapter that mirrors the DynamoDB single-table model without an AWS account. The build produces one static binary per target architecture, a minimal multi-stage runtime image, and a Lambda zip whose unzipped size must stay under 250 MB and whose zipped size must stay under 50 MB (https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html). The binding dependency list names `modernc.org/sqlite` alongside `aws-sdk-go-v2` and `aws-lambda-go`.

## Decision

`modernc.org/sqlite` is the only SQLite driver. CGO is disabled for every build target.

| Element | Rule |
|---|---|
| Driver | `modernc.org/sqlite` |
| CGO | Disabled; cross-compilation is a pure Go build for arm64 and amd64 |
| Mode | Write-ahead logging, single writer, one replica |
| Storage | A persistent volume in Compose and Kubernetes |
| Schema | Mirrors the single-table entities, including the quota, reservation and outbox tables, so the governor behaves identically |
| Access | Parameterized statements only; no string-built SQL |
| Equivalence | Contract tests assert that the SQLite and DynamoDB adapters produce the same domain outcomes |

## Consequences

| Effect | Detail |
|---|---|
| Positive | No C toolchain in the build image, no cross-compilation toolchain matrix, one reproducible build command per architecture |
| Positive | A static binary runs in a minimal image with no libc dependency, which shrinks the container attack surface |
| Positive | The same module builds `cmd/jobradar` and `cmd/lambda` without a separate build environment |
| Positive | The governor's conditional-write semantics are testable locally with the same assertions used against DynamoDB |
| Negative | A single-writer database forbids horizontal scaling of the container without a different persistence strategy |
| Negative | The pure-Go driver is expected to be slower and to produce a larger binary than a CGO-based driver; Unverified assumption, no measurement in `facts.md` establishes the difference |
| Negative | Driver-specific SQL behaviour must be covered by contract tests rather than assumed identical to the C implementation |

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| A CGO-based SQLite driver | Would require a C toolchain and a cross-compilation setup in the build image; Unverified assumption, not established by `facts.md`, but the build complexity is the reason to avoid it regardless |
| An embedded key-value store | Diverges from the relational mirror and would need a second query model and a second set of contract tests |
| PostgreSQL for local development | Deferred; adds a service to the default profile and a second SQL dialect |
| Requiring DynamoDB Local for every local run | It remains available in the `aws-emulation` Compose profile, but making it mandatory would burden the default local profile |
| An in-memory store for tests only | Would not exercise durability, write-ahead recovery or conditional-write conflicts, which are the behaviours that matter |
