# 0001 Modular monolith in Go with hexagonal boundaries

## Status

Accepted

Status update 2026-12-29: a [PostgreSQL adapter](../runbooks/local.md) exists for self-hosted use and adds `github.com/jackc/pgx/v5` to the dependencies; AWS stays on DynamoDB.

## Context

The MVP serves one candidate and must run in three environments without three copies of the business logic: AWS serverless, Docker Compose and Kubernetes. The recurring infrastructure cost target is zero, so every additional network hop, service or always-on process is a cost and an attack surface. Specification section 5 asks for hexagonal architecture and a modular monolith for the MVP; section 7 requires contract tests proving that adapters preserve equivalent domain behaviour.

## Decision

One Go module, one deployable unit, two binaries.

| Element | Decision |
|---|---|
| Binaries | `cmd/jobradar` with subcommands `serve`, `tick`, `admin`, `mock`; `cmd/lambda` |
| `internal/domain` | Standard library only; jobs, sources, candidates, applications, matching, events |
| `internal/application` | Imports domain and `pkg/`; declares every port; holds the use cases |
| `internal/infrastructure` | Implements the ports; never imported by domain or application |
| `pkg/resourcegovernor` | Independent library; never imports `internal/` |
| Ports | `Provider`, `SourceStore`, `JobStore`, `MatchStore`, `ApplicationStore`, `OutboxStore`, `EventStore`, `StateStore`, `Notifier`, `Clock`, `UsageProvider`, and `resourcegovernor.Store` declared in `pkg/resourcegovernor` |
| Dependencies | Standard library, `aws-sdk-go-v2`, `aws-lambda-go`, `modernc.org/sqlite` |
| Configuration | JSON files under `configs/` |

Package boundaries follow domain concepts, not technical layers invented for their own sake. A package is created when it owns a rule, not when it owns a file.

## Consequences

| Effect | Detail |
|---|---|
| Positive | One process, no inter-service latency, no service discovery, one artifact to build and scan |
| Positive | Import direction is checkable by reading imports; a violation is visible in review and in `go vet` |
| Positive | The same use cases run under Lambda, a local ticker and a CronJob, so cost accounting exists once |
| Positive | Swapping DynamoDB for SQLite changes one adapter, not a use case |
| Negative | A single deployable means a bad release affects every capability at once; the bounded tick and the kill switch are the containment |
| Negative | Extracting a service later requires promoting a port to a network contract; the port list is the seam where that would happen |
| Neutral | Contract tests in `tests/contracts` become mandatory, because nothing else proves adapter equivalence |

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Microservices per capability | Each service adds an always-on cost, a network boundary and a deployment identity; incompatible with the zero-cost target for a single user |
| One Lambda function per capability with fan-out | Multiplies billed requests and creates a recursion risk; the governor cannot bound a fan-out it does not initiate |
| Separate server, worker and CLI codebases as proposed in specification section 38 | Three copies of scheduling and accounting; explicitly forbidden by section 7 |
| A framework-heavy monolith with dependency injection and an ORM | Enlarges the audited dependency surface beyond the three named modules for no functional gain |
| PostgreSQL as the primary store | Deferred; a managed relational database is a prohibited resource in the cost model |
