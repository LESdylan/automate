# Local runbook

Run JobRadar42 on a workstation with no cloud account and no credentials. Four paths exist:
a local process with the memory driver, the `core` Compose profile with SQLite, the
`development` Compose profile with SQLite and the mock providers, and the optional `extended`
Compose profile with PostgreSQL and the mock providers.

## Prerequisites

| Requirement | Needed for | Notes |
|---|---|---|
| `git`, `bash`, `make`, `curl`, `tar`, `unzip`, `sha256sum` | Every path | The Makefile resolves the repository root with `git rev-parse`, so run it inside the clone or worktree |
| Go | Nothing | `make init` installs the pinned toolchain into `.tools/`; a system Go is not used |
| Docker Engine with the `docker compose` plugin | `docker-*`, `dev-*`, `smoke` | Compose v2 syntax (`--profile`, `--wait`) is required |
| `curl` on the host | `make smoke` | The last step queries the published mock port |
| Network access | `make init`, `make audit`, image builds | Module and tool downloads, the vulnerability database, and the base images |

No AWS account, registry login or Telegram bot token is required to evaluate the local paths.

## make init

`make init` runs `scripts/bootstrap-tools.sh`, which verifies every download against a pinned
SHA-256 and installs into `.tools/`.

| Tool | Version | Installation |
|---|---|---|
| Go | 1.27.5 | Tarball into `.tools/go` |
| golangci-lint | 2.16.0 | Release binary into `.tools/bin` |
| Terraform | 1.17.3 | Release binary into `.tools/bin` |
| kind | 0.33.0 | Release binary into `.tools/bin` |
| govulncheck | 1.11.0 | `go install golang.org/x/vuln/cmd/govulncheck@v1.11.0` into `.tools/bin` |

| Command | Effect |
|---|---|
| `make gate` | `gofmt` check, `go vet`, golangci-lint, the comment policy, `go test -race` |
| `make audit` | `govulncheck ./...` against the live vulnerability database |
| `make build` | Static binary at `bin/jobradar`, version stamped through `-ldflags` |

## make dev

`make dev` runs `serve` in the foreground with `JOBRADAR_STORAGE_DRIVER=memory`. The tick interval
is 1 minute, the HTTP listener is `127.0.0.1:8080`, and all state is in-process and lost on exit.
Stop it with Ctrl-C; SIGTERM and SIGINT both finish the running tick before exit.

| Command | Effect |
|---|---|
| `make dev` | `serve` with the memory driver |
| `bin/jobradar tick` | One tick, then exit |
| `bin/jobradar admin status` | Pause state and operating mode as JSON |
| `bin/jobradar admin usage` | Governor counters as JSON |
| `bin/jobradar admin pause -reason maintenance` | Manual pause, stays until `resume` |
| `bin/jobradar admin resume` | Clear the manual pause |
| `bin/jobradar health` | GET `/readyz` on the configured listener; exit 0 on HTTP 200, otherwise 1 |
| `bin/jobradar mock` | Mock providers and mock Telegram on the configured listener |

Configuration is read from `JOBRADAR_CONFIG` or `-config <file>`, then overridden by `JOBRADAR_*`
environment variables. `configs/jobradar.example.json` documents every field.

| Variable | Example | Effect |
|---|---|---|
| `JOBRADAR_CONFIG` | `configs/jobradar.container.json` | Configuration file to load |
| `JOBRADAR_STORAGE_DRIVER` | `memory`, `sqlite`, `postgres` | Persistence adapter; `dynamodb` is not built into this binary |
| `JOBRADAR_STORAGE_PATH` | `/data/jobradar.db` | SQLite file, required for the `sqlite` driver |
| `JOBRADAR_POSTGRES_DSN` | `postgres://user:pass@host:5432/db` | PostgreSQL connection string, read only from the environment variable named by `storage.dsn_env`; required for the `postgres` driver and never written to a config file or log |
| `JOBRADAR_HTTP_LISTEN` | `127.0.0.1:8080` | HTTP listener for `serve` and `mock` |
| `JOBRADAR_TICK_INTERVAL` | `2s` | Interval of the internal ticker |
| `JOBRADAR_TELEGRAM_TOKEN` | a bot token | Read from the environment only, never from a config file |

## Compose profiles

Nothing starts without an explicit profile. `compose.yaml` sets the project name `jobradar42`.
Secrets come only from the environment; Compose reads an optional `.env` file, and `.env.example`
lists the names with placeholder values.

| Profile | Service | Command | Config mounted read-only | Volume | Published port |
|---|---|---|---|---|---|
| `core` | `jobradar` | `serve` | `configs/jobradar.container.json` | `jobradar-data` | `127.0.0.1:${JOBRADAR_HTTP_PORT:-8080}` |
| `development` | `mock` | `mock` | None, environment only | None | `127.0.0.1:${JOBRADAR_MOCK_PORT:-8081}` |
| `development` | `jobradar-dev` | `serve` | `configs/jobradar.dev.json` | `jobradar-dev-data` | `127.0.0.1:${JOBRADAR_HTTP_PORT:-8080}` |
| `extended` | `postgres` | server image entrypoint | None | `jobradar-postgres-data` | None, compose network only |
| `extended` | `mock-extended` | `mock` | None, environment only | None | `127.0.0.1:${JOBRADAR_MOCK_PORT:-8081}` |
| `extended` | `jobradar-extended` | `serve` | `configs/jobradar.extended.json` | None, state in PostgreSQL | `127.0.0.1:${JOBRADAR_HTTP_PORT:-8080}` |

`configs/` is mounted at `/etc/jobradar` read-only. `jobradar-dev` points the provider and Telegram
base URLs at `http://mock:8081`, sets `allow_private_networks` to true, ticks every 2 s, and starts
only once `mock` is healthy. Its Telegram token defaults to `dev-token` and is overridden by
`JOBRADAR_TELEGRAM_TOKEN`.

The `extended` profile mirrors `development` but stores state in PostgreSQL. `postgres` runs the
pinned image `postgres:17.12-alpine` with a health check, CPU and memory limits and its own volume;
it publishes no port outside the compose network. Its password comes only from `POSTGRES_PASSWORD`
with no default in `compose.yaml`; `.env.example` lists the name with an empty value.
`jobradar-extended` reads `configs/jobradar.extended.json`, points the provider and Telegram base
URLs at `http://mock-extended:8081`, and receives `JOBRADAR_POSTGRES_DSN` built from that password.
Migrations run at startup, as with SQLite. Set `POSTGRES_PASSWORD` before `extended-up`; the smoke
test generates a random one for its own run.

Every service runs as `65532:65532` with a read-only root filesystem, `/tmp` on tmpfs, all
capabilities dropped, `no-new-privileges:true`, 0.50 CPU, a 256 MiB memory limit and a 64 MiB
reservation, `restart: unless-stopped` and a 15 s stop grace period.

| Command | Effect |
|---|---|
| `make docker-build` | Build `jobradar42:dev` for the host architecture |
| `make docker-buildx` | Build linux/amd64 and linux/arm64 by cross-compilation, no push, no local load |
| `make docker-up` / `make docker-down` | Start and stop the `core` profile |
| `make dev-up` / `make dev-down` | Start and stop the `development` profile |
| `make extended-up` / `make extended-down` | Start and stop the `extended` profile; set `POSTGRES_PASSWORD` first |
| `make smoke` | Run `scripts/smoke-compose.sh` |
| `make extended-smoke` | Run `scripts/smoke-extended.sh` |

`VERSION` overrides the stamped binary version, `IMAGE_TAG` the image tag; the default image is
`jobradar42:dev`.

## Smoke test

`make smoke` builds the image, starts the `development` profile under a unique project name on
ports 18080 and 18081, and always runs `down -v` on exit, including on failure. It prints one line
per step and stops at the first failure.

| Step | Check |
|---|---|
| 1 | `up -d --build --wait` reaches healthy |
| 2 | `health` inside `jobradar-dev` exits 0 |
| 3 | `admin usage` reports consumption above zero, so ticks ran |
| 4 | After `restart jobradar-dev`, usage is at least the recorded value and grows again |
| 5 | `admin pause -reason smoke` reports paused, `admin resume` reports not paused |
| 6 | The container runs as `65532:65532` with a read-only root filesystem, and the mock answers a Greenhouse list request on its published port |

`make extended-smoke` runs the same assertions as the end-to-end test against PostgreSQL: a silent
baseline, exactly one notification after a new job, still one after a restart, then pause and
resume. It starts the `extended` profile under its own project name on ports 18084 and 18085,
generates a random `POSTGRES_PASSWORD` for the run, and always removes the stack and its volume on
exit, including on failure. Its ports and project name do not collide with the other smoke scripts.

## Ports

| Port | Service | Binding |
|---|---|---|
| 8080 | `jobradar`, `jobradar-dev` and `jobradar-extended` | `127.0.0.1`, override with `JOBRADAR_HTTP_PORT` |
| 8081 | `mock` and `mock-extended` | `127.0.0.1`, override with `JOBRADAR_MOCK_PORT` |
| 5432 | `postgres` | Not published; reachable only inside the compose network |
| 18080 | `jobradar-dev` during `make smoke` | `127.0.0.1`, fixed by the script |
| 18081 | `mock` during `make smoke` | `127.0.0.1`, fixed by the script |
| 18084 | `jobradar-extended` during `make extended-smoke` | `127.0.0.1`, fixed by the script |
| 18085 | `mock-extended` during `make extended-smoke` | `127.0.0.1`, fixed by the script |

`core` and `development` both publish `JOBRADAR_HTTP_PORT`. To run them at the same time, give one
of them a different value; the smoke test already uses 18080 and 18081 so it cannot collide with
either stack.

| Endpoint | Meaning |
|---|---|
| `GET /healthz` | Process is alive |
| `GET /readyz` | System state is readable; reports the age of the last tick |

## Where state lives

| Path | Content | Lifetime |
|---|---|---|
| `/data/jobradar.db` | SQLite database: sources, jobs, governor counters, lease, cursors | Named volume `jobradar-data` or `jobradar-dev-data` |
| PostgreSQL `jobradar` database | Same entities as SQLite, for the `extended` profile | Named volume `jobradar-postgres-data` in the `postgres` service |
| `/data/jobradar.db-wal`, `/data/jobradar.db-shm` | Write-ahead log and shared memory | Same volume, removed on a clean close |
| `/etc/jobradar` | Configuration, mounted read-only from `configs/` | Host directory |
| `/tmp` | Temporary files | tmpfs, discarded on stop |
| Process memory | Everything, with the `memory` driver | Lost on exit |

`serve` runs `Purge` at most once per hour to delete expired rows in bounded batches. The binary
holds no state outside `/data`.

## How to reset

| Goal | Command |
|---|---|
| Stop `core` and keep the data | `make docker-down` |
| Stop `core` and delete the data | `docker compose --profile core down -v` |
| Stop `development` and delete the data | `docker compose --profile development down -v` |
| Reset a local `make dev` run | Stop the process; the memory driver holds nothing |
| Reset a local SQLite file | Delete the file and its `-wal` and `-shm` siblings before restarting |
| Remove the smoke stack | Nothing to do; the script always runs `down -v` |

Deleting a volume deletes every job, match and governor counter it holds. The next start recreates
an empty database and applies the migrations again.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| `bind: address already in use` on start | Another stack or process holds the host port | Set `JOBRADAR_HTTP_PORT` or `JOBRADAR_MOCK_PORT` in `.env`, or stop the other stack |
| `permission denied` writing `/data/jobradar.db` | The volume directory is not owned by `65532:65532` | Recreate the volume with `down -v`; a fresh named volume is initialised from the image directory, which the Dockerfile creates with that owner |
| `read-only file system` | A write outside `/data` and `/tmp` | Only those two paths are writable; change the configuration instead of writing elsewhere |
| Container stays `unhealthy` | No listener on the configured port, or the state is unreadable | `docker compose logs jobradar-dev`, then `docker compose exec jobradar-dev /jobradar health` |
| `storage driver not built in this binary` | `JOBRADAR_STORAGE_DRIVER=dynamodb` | Use `memory` or `sqlite`; the DynamoDB adapter ships with the AWS runtime |
| `sqlite storage path required` | `sqlite` driver with an empty path | Set `storage.path` or `JOBRADAR_STORAGE_PATH` |
| `the postgres driver requires a DSN in JOBRADAR_POSTGRES_DSN` | `postgres` driver with the environment variable unset | Export the variable named by `storage.dsn_env`; the value is never read from a config file |
| Smoke test fails at step 3 | Ticks are paused or the governor refused a reservation | `docker compose exec jobradar-dev /jobradar admin status` and `admin usage` before the teardown removes the stack |
| `make audit` fails to reach the database | No network access | Re-run with network access; the vulnerability database is fetched at run time |

## Governor clock reset

Use this procedure when the verified UTC time is more than one minute behind `LastActedAt` or exceeds `LastActedAt + MaxClockAdvance` with a positive bound. A long idle interval can exceed the bound because unchanged reads leave the action time unchanged. The reset is a governor API operation.

The CLI wraps the reset:

```sh
bin/jobradar admin reset-clock -actor <name> -reason <text>
```

| When | What it does |
|---|---|
| The tick log or `admin status` reports a refused clock reading and names `admin reset-clock` | Calls `ResetClock` with the current UTC time, the operator name and the reason. Both flags are required; the command exits non-zero on refusal. |
| After a successful reset | Prints the resulting pause state: paused, actor, reason. The system stays manually paused. |

`admin resume` is the separate second step. The reset only re-bases the clock and pauses; it does
not resume. Follow the usage review below before resuming.

1. Stop workers and scheduled ticks. Correct the clocks on every writer and verify the current UTC time independently.
2. On the affected store, call `governor.ResetClock(ctx, now, actor, reason)` with the verified time, the operator identity and the reason for the correction. The time must be nonzero and both strings must be nonempty. If the conditional write conflicts, check for another writer and verify the time again.
3. Check `governor.PauseState(ctx)` for a manual pause with the supplied actor and reason. Review open holds, usage and the provider snapshot before resuming. The reset preserves counters, holds, ledger entries and the provider snapshot. **Usage recorded during the wrong reading stays in the future period.** Future ledger buckets count at the corrected time for overlap and forecast, but the period counters of the current month and day do not include that usage, so a resource with no provider snapshot under-reports it. If the stored snapshot is dated after the corrected time, call `governor.Reconcile(ctx, snapshot)` with a verified current snapshot. Keep work paused if current charges cannot be verified.
4. Before `admin resume`, compare `bin/jobradar admin usage` with the provider's own figures for the same period. This step is required. When a limit may already be passed, stay paused until the next period instead of resuming.
5. Call `governor.Resume(ctx, actor)` through the existing resume control. The reset leaves the mode at `PAUSED` with a recovery hold starting at the reset time, so the governor refuses the resume until one hold of 30 minutes has elapsed and the mode steps down to CRITICAL. If it refuses for another reason, resolve the accounting or mode restriction first. Verify the operating mode and current period before restarting workers and ticks.

## Open assumptions

Every row is an Unverified assumption. Docker is not available in the authoring sandbox, so the
image build, the Compose validation and the smoke test were not executed here.

| Assumption | Consequence if it does not hold |
|---|---|
| Docker initialises an empty named volume from the image directory, including its `65532:65532` ownership | A fresh volume would be root-owned and SQLite could not write; the volume would need an explicit ownership fix |
| The pinned `golang:1.27.5-bookworm` and `distroless/static-debian12:nonroot` digests resolve for linux/amd64 and linux/arm64 | `make docker-buildx` fails on the missing platform manifest |
| Compose v2 accepts the `cpus`, `mem_limit`, `mem_reservation`, `tmpfs` and `profiles` fields as written, and `--wait` waits for health | `docker compose config` rejects the file or `up --wait` returns before the services are ready |
| The compose build loads the image into the local image store under the `default` buildx builder | The smoke test or the image scan cannot find `jobradar42:dev` |
| `curl`, `sed` and `grep` on the host behave as POSIX/GNU utilities | The smoke test parsing steps fail |
| Host ports 18080 and 18081 are free during `make smoke` | The smoke stack cannot publish its ports |
