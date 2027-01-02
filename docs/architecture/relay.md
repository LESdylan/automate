# Relay architecture

Status: **design, under review**. The watcher is built. Everything this document calls the
workshop is not built yet; the section [What exists today](#what-exists-today) says which is which.

## Purpose

`automate` is a personal system that does work for one owner without a hosting bill. A free,
always-on watcher notices things. GitHub records and ships the work. AI acts only on the owner's
own computers, and only while they are on.

The name is Relay because each server runs one leg and hands the work to the next. No server does
another server's job.

## The one law

**Thinking happens only in the workshop.** No AI model is called from AWS or from a GitHub-hosted
runner, and no AI credential is stored on either. A computer that is off means no AI activity and
no AI spending.

## Roles

| Role | Where | Its one job | Runs | Cost rule |
|---|---|---|---|---|
| Watcher | AWS Lambda, DynamoDB, EventBridge Scheduler | Check job boards on a schedule, score, notify on Telegram, hold the private data | Always | USD 0 inside the free allowances; the [resource governor](cost-model.md) reduces work, then pauses |
| Desk | GitHub | Hold the code, the public task list, reviews, releases and deployments | On repository events | USD 0: standard hosted runners are free for public repositories |
| Workshop | A computer the owner registered | Fetch tasks and run AI agents on them | Only while that computer is on | No hosting; AI accounts the owner already has |
| Door | Fly.io | Public entry for instant replies or incoming webhooks | Closed | Not free ([evaluation](fly-io-evaluation.md)); stays closed under the USD 0 rule |
| Remote | Telegram | Notifications, commands and approvals from a phone | Always | USD 0 |

The watcher is the JobRadar engine described in the rest of this folder. It keeps that name for its
program, its settings and its chart.

## Why the roles are split this way

| Constraint | Source | Consequence |
|---|---|---|
| Scheduled workflows run at most every 5 minutes, can be delayed and can be dropped | [Events that trigger workflows](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows) | GitHub cannot be the clock. AWS keeps it |
| Actions must not be used as part of a serverless application, and hosted runners only for work on the repository's own software | [GitHub terms for additional products](https://docs.github.com/en/site-policy/github-terms/github-terms-for-additional-products-and-features) | Hosted runners do CI, release and deployment, nothing personal |
| Self-hosted runners "should almost never be used for public repositories" | [Secure use reference](https://docs.github.com/en/actions/reference/security/secure-use) | The workshop is not a runner. It fetches its own work |
| A job waiting for a runner is cancelled after 24 hours | [Actions limits](https://docs.github.com/en/actions/reference/limits) | A task is a stored record, never a waiting job |
| A Lambda function has no disk, no shell and a short timeout | [Runtime environments](runtime-environments.md) | Agents that need a checkout and minutes of work cannot run on the watcher |
| The repository is public, so its issues and logs are public | Repository setting | Private work never passes through GitHub |

## Links between servers

Every link is opened by the side that needs something. No server accepts inbound connections from
another, and the workshop opens no port.

| From | To | What travels | How it is authenticated |
|---|---|---|---|
| Workshop | Desk | Reads public tasks; pushes branches and opens pull requests | The owner's GitHub login on that computer |
| Workshop | Watcher | Reads private tasks and events; writes results | The owner's AWS credentials on that computer, limited to the watcher's table |
| Desk | Watcher | Deployments | Short-lived identity through [GitHub OIDC](../runbooks/aws.md#iam); GitHub stores no AWS key |
| Watcher | Remote | Notifications and command replies | The bot token in Parameter Store |
| Remote | Watcher | Commands and approvals | Telegram user IDs on the allow list |

```mermaid
flowchart LR
    R[Remote: Telegram] -->|commands, approvals| W[Watcher: AWS]
    W -->|notifications| R
    D[Desk: GitHub] -->|deploys, short-lived identity| W
    S[Workshop: owner's computer] -->|reads public tasks, opens pull requests| D
    S -->|reads private tasks, writes results| W
    F[Door: Fly.io, closed] -.->|not connected| W
```

## Two task lists

| List | Holds | Stored in | Who may add to it |
|---|---|---|---|
| Public | Work on code in public repositories | GitHub issues | Only the owner's account; issues from anyone else are ignored |
| Private | Anything that involves the profile, applications or other personal data | The watcher's table | The watcher itself, and the owner through Telegram |

A private task can be queued from a phone while every computer is off. It waits in the table until
a workshop starts.

## Task lifecycle

```mermaid
sequenceDiagram
    participant W as Watcher
    participant S as Workshop
    participant A as AI tool
    participant O as Owner
    W->>W: store a task (new strong match, or a Telegram command)
    Note over S: computer starts
    S->>W: fetch open private tasks
    S->>S: read the recipe, check the budget
    S->>A: run in a sandbox
    A-->>S: draft
    S->>W: store the result
    W->>O: Telegram notice with the draft
    O->>W: approve, edit or discard
```

A public task follows the same path with GitHub in place of the watcher: the workshop reads the
issue, runs the recipe in a sandbox, and opens a pull request.

## Recipes

An automation is one recipe file. Adding an automation means adding a recipe, not new plumbing.

| Field | Meaning |
|---|---|
| Trigger | What creates a task: an event from the watcher, a label on an issue, a schedule, a command |
| List | Public or private |
| Inputs | What the agent is given, and nothing else |
| May touch | The repositories and paths it may change; whether it may reach the network |
| AI | The capability it needs, so the chooser can pick a tool |
| Budget | The most runs per day and the longest run |
| Approval | What happens to the result: a draft for the owner, a pull request, or a low-risk merge |

First recipes, in build order:

| Recipe | List | Result |
|---|---|---|
| Application prep | Private | A fit analysis, a tailored cover letter and CV points for a strong match, as drafts |
| Code agent | Public | A pull request for a task the owner wrote, reviewed by a second agent |
| Daily briefing | Private | One Telegram message: new jobs, follow-ups due, tasks finished, quotas left |
| Repo upkeep | Public | Dependency and vulnerability checks, stale documentation, failing checks |

## Choosing an AI tool

The workshop tries tools in the owner's order and skips one that is out of quota or not logged in.

| Order | Tools | Note |
|---|---|---|
| 1 | Gemini through Antigravity (`agy`) | Paid account |
| 2 | Claude, Codex, Qwen | Accounts the owner is logged into |
| 3 | opencode with free hosted models | Rate-limited by the provider |
| 4 | freebuff | No unattended mode today, so it is never chosen |

AI runs are counted and capped with the same [resource governor](algorithms.md) that caps AWS use.
A cap that is reached stops new runs; it never falls through to a paid service.

## What needs the owner

| Action | Rule |
|---|---|
| Sending an application, contacting anyone | Never automatic. The system stops at a draft |
| Merging a documentation-only change or a patch-level dependency update, with every check green | The agent may merge it |
| Merging anything else, including workflows, infrastructure and security-related files | The owner merges |
| `terraform apply`, enabling a schedule | The owner approves the exact plan |
| Showing the profile to a hosted AI | Allowed by the owner for any hosted AI; the order above means free models see it only when every other tool is out of quota |
| Spending money | Not allowed beyond accounts the owner already pays for |

## Growth

| Direction | How the design carries it |
|---|---|
| More automations | One recipe file each |
| More repositories | An opt-in list; the code agent and upkeep serve a repository only once it is listed |
| More computers | Each is registered by the owner and takes tasks through a lease, so two never run the same task |
| More people | Each person deploys their own copy with their own accounts. The owner may also add a few people to their watcher as [notification-only users](multi-user.md); their profiles are never sent to an AI |

## What exists today

| Part | State |
|---|---|
| Watcher: discovery, matching, Telegram, governor, storage, Terraform | Built. Deployed to AWS in `eu-south-2` since 2026-12-30 ([runbook](../runbooks/aws.md)) |
| Desk: CI, releases, branch rules, the `production` environment | Built |
| Event list with acknowledgement | Built, over the local HTTP API only |
| Workshop reading the watcher's table from a computer | Built and tested on local storage; no credentials exist yet for the deployed table ([workshop](workshop.md)) |
| Private task records and the Telegram command that queues one | Built (`/prep`); not in a release yet |
| Workshop program: fetch, sandbox, chooser, recipes | Built for one tool and one recipe: `jobradar workshop`. Recipes are code, not files, so far |
| The four recipes | Application prep is built. Code agent, daily briefing and repo upkeep are not |
| Door | Not built, and not planned under the USD 0 rule |

## Known limits of the design

- A task queued while every computer is off waits until one starts. Nothing in this design answers
  with AI in real time.
- The watcher checks Telegram on its schedule, so a command can take up to one interval to be seen.
- The workshop holds the owner's AI logins and AWS credentials. A compromised computer compromises
  the system; the sandbox limits what an agent can reach, not what the computer's owner account can.
- Public tasks and their pull requests are visible to everyone.
- On a public repository, a recipe that reads issue text treats it as untrusted input even when the
  owner wrote it.
