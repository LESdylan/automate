# automate

Personal automation that runs on free servers. A watcher on AWS checks job boards and notifies on
Telegram, GitHub holds the code and ships it, and AI agents run only on the owner's own computer.
The design is the [Relay architecture](docs/architecture/relay.md); the watcher is built, the AI
side is not yet.

## The watcher: JobRadar

A personal job discovery and notification engine. It polls employer job boards, scores new
openings against a configurable candidate profile, and sends the relevant ones to Telegram.
It is designed to run inside the always-free allowances of a cloud account, under a resource
governor that reduces work, then pauses, before any quota is exhausted.

## Status

| Phase | Scope | State |
|---|---|---|
| 0 | Architecture and feasibility study | Done |
| 1 | Domain, resource governor, kill switch | Built |
| 2 | Local environment with Docker Compose and mocks | [Built](docs/runbooks/local.md) |
| 3 | Greenhouse, Lever and Ashby discovery, deduplication, matching | [Built](docs/providers/README.md) |
| 4 | Telegram interface and application tracking | [Built](docs/runbooks/telegram.md) |
| 5 | AWS serverless deployment with Terraform | Code built and validated offline only. Nothing is deployed to AWS |
| 6 | Optional n8n integration | [Built](docs/architecture/n8n.md) |
| 7 | Optional Kubernetes deployment | [Built for kind](docs/runbooks/kubernetes.md). Not run on a cloud provider |
| 8 | Extensions, listed below | Built, except the items listed as not built |

Built in phase 8, each optional:

- [PostgreSQL storage](docs/runbooks/local.md)
- [RSS and Atom feeds](docs/providers/rss.md)
- [AI matching stage with Ollama](docs/architecture/ai-stage.md)
- [Prometheus metrics](docs/architecture/metrics.md)
- [Telegram webhook mode](docs/runbooks/telegram.md#webhook-mode)
- [Source discovery with human approval](docs/architecture/source-discovery.md)
- [Multiple users with roles and limits](docs/architecture/multi-user.md)

Not built: Redis, SmartRecruiters, Workday and Fly.io deployment.

The [Helm chart](docs/runbooks/kubernetes.md#optional-features) configures these options, except Telegram webhook mode. PostgreSQL and Ollama must already run; the chart does not deploy them.

## Where to start

- [Relay architecture](docs/architecture/relay.md): which server does what, how they connect and
  what is built.
- [Feasibility study](docs/architecture/feasibility-study.md): verdict, requirements, roadmap and
  the map of every design document.
- [Cost model](docs/architecture/cost-model.md): what fits the free allowances and what does not.
- [Decision records](docs/adr/README.md).

## Development

```sh
make init
make gate
```

`make init` installs the pinned toolchain into `.tools/` with checksum verification.
`make gate` runs formatting, vet, lint, the comment-free policy checks and the race-enabled tests.

## License

[MIT](LICENSE). n8n, used only as an optional integration, is under its own
[Sustainable Use License](https://github.com/n8n-io/n8n/blob/master/LICENSE.md) and is not
distributed with this project.
