# JobRadar42

A personal job discovery and notification engine. It polls employer job boards, scores new
openings against a configurable candidate profile, and sends the relevant ones to Telegram.
It is designed to run inside the always-free allowances of a cloud account, under a resource
governor that reduces work, then pauses, before any quota is exhausted.

## Status

Phase 0 is complete: the architecture and feasibility study. Code lands phase by phase.

| Phase | Scope | State |
|---|---|---|
| 0 | Architecture and feasibility study | Done |
| 1 | Domain, resource governor, kill switch | In progress |
| 2 | Local environment with Docker Compose and mocks | Planned |
| 3 | Greenhouse, Lever and Ashby discovery, deduplication, matching | Planned |
| 4 | Telegram interface and application tracking | Planned |
| 5 | AWS serverless deployment with Terraform | Planned |
| 6 | Optional n8n integration | Planned |
| 7 | Optional Kubernetes deployment | Planned |

## Where to start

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
