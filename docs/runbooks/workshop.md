# Workshop runbook

Run the workshop on the owner's computer: the program that takes a draft queued from Telegram,
runs one AI command-line tool and stores the result for the watcher to deliver. What it does and
why is in [the workshop design](../architecture/workshop.md).

## What it needs

| Need | Where | Notes |
|---|---|---|
| The `jobradar` binary | `~/.local/bin/jobradar` | `make build`, then `install -m 0755 bin/jobradar ~/.local/bin/jobradar` |
| A config file | `~/.config/jobradar/workshop.json`, mode 0600 | The same `storage`, `candidate` and `telegram` sections as the watcher. It names the owner, so it is never committed |
| Access to the watcher's table | An AWS profile, or `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` in the environment | Read and write on the one table is enough. The Telegram token is not needed |
| One AI command-line tool, logged in | On `PATH` | `agy` is the only tool in the table today |

For the deployed watcher the config file is the `config` object of the ignored
`production.tfvars.json`.

## Run once

```sh
AWS_PROFILE=jobradar-workshop jobradar -config ~/.config/jobradar/workshop.json workshop -once
```

| Outcome in the log | Meaning |
|---|---|
| `idle` (debug level) | No open task |
| `skipped_overlap` | Another workshop holds the lease |
| `skipped_paused` | The watcher is paused |
| `finished` | A draft was stored; the watcher delivers it on its next run |
| `failed_retry` | The tool failed or its answer was refused; the task stays open |
| `failed_exhausted` | The third attempt failed; the watcher reports the failure |
| `failed_invalid_task`, `failed_missing_job` | The task cannot be worked; the watcher reports the failure |
| `budget_exhausted` | The daily limit of tool starts is used up |
| `error` | A storage call failed; the pass exits with a non-zero code |

Set `JOBRADAR_LOG_LEVEL=debug` to see idle passes. Without `-once` the program repeats the pass
every 60 seconds until it is stopped.

## Start at login

`infra/systemd/jobradar-workshop.service` is a systemd user unit. It expects the binary and the
config file at the paths above and an AWS profile named `jobradar-workshop`.

```sh
install -D -m 0644 infra/systemd/jobradar-workshop.service ~/.config/systemd/user/jobradar-workshop.service
systemctl --user daemon-reload
systemctl --user enable --now jobradar-workshop.service
```

| Task | Command |
|---|---|
| State | `systemctl --user status jobradar-workshop.service` |
| Log | `journalctl --user -u jobradar-workshop.service` |
| Stop until the next login | `systemctl --user stop jobradar-workshop.service` |
| Stop for good | `systemctl --user disable --now jobradar-workshop.service` |

A user unit starts when the owner logs in and stops when the last session ends. The AI tool is
found through the user manager's `PATH`; `systemctl --user show-environment` prints it.

## Checks made

| Check | Date | Result |
|---|---|---|
| One pass against the deployed table with no task queued | 2027-01-02 | `idle`, exit code 0 |
