# Workshop

Status: **proposed, being built**. The section [What exists today](#what-exists-today) says which
parts exist. The decisions marked "default" are the builder's and wait for the owner's review.

The workshop is the program that runs on the owner's computer in the
[Relay architecture](relay.md). It takes private tasks queued from Telegram, asks an AI tool for a
draft, and stores the draft for the watcher to deliver. It never applies for a job and never
contacts anyone.

The first recipe is `prep`: application preparation and company insight for one job.

## Flow

| Step | Where | What happens |
|---|---|---|
| 1. Queue | Watcher | The owner presses `Draft application` on an alert or `Draft <n>` under `/latest` or `/top`, or sends `/prep <job id>`. One open task is stored |
| 2. Take | Workshop | It lists open tasks, oldest first, and takes the `workshop` lease |
| 3. Draft | Workshop | It loads the job and the profile, builds the prompt and runs one AI tool |
| 4. Finish | Workshop | In one transaction the open task becomes a finished task holding the draft |
| 5. Deliver | Watcher | The next run sends the draft to the owner on Telegram, then deletes the task |

## What the draft contains

| Section | Content |
|---|---|
| Real target | What the job seems to need behind its wording |
| Fit | Matches, gaps and unknowns between the profile and the job |
| How to apply | What to stress, and how to present it truthfully |
| Company patterns | Profiles the company tends to choose |
| Cover letter | A short draft with placeholders for facts the profile does not hold |
| CV points | Points to move up or reword |

Every statement about the company carries one label.

| Label | Meaning |
|---|---|
| General knowledge, unverified | The model recalls it. No source was read |
| Source | It comes from a source supplied in the prompt |

The first version supplies no outside source, so every company statement is general knowledge.
Glassdoor, Indeed, Blind and Kununu forbid automated reading and are never read. Testimony from an
allowed source is a later step.

## Storage

Tasks live in the watcher's table, with no new index
([ADR 0003](../adr/0003-dynamodb-single-table-fixed-provisioned-capacity-no-secondary-index.md)).

| Item | Partition key | Sort key |
|---|---|---|
| Open task | `TASK#OPEN` | `<recipe>#<user id>#<job id>` |
| Finished task, not yet delivered | `TASK#DONE` | `<recipe>#<user id>#<job id>` |

The partition is the state, so each list is one query. The task ID is built from the recipe, the
user and the job, so a repeated command cannot create a second task. A delivered task is deleted;
any other task expires after 30 days. At most 20 tasks may be open.

## Delivery

The watcher queries `TASK#DONE` once per run, with an eventually consistent read.

| Rule | Value |
|---|---|
| Stored draft | At most 6,000 bytes; a longer answer is cut at a line end with a notice |
| Telegram messages | At most 3 per draft, each within Telegram's 4,096 character limit |
| Attempts | 5, counted before sending |
| Critical or Paused mode | Nothing is sent; the task waits |
| Crash after sending | A message can arrive twice. A repeated draft is preferred to a lost one |

The cost of the empty query on every run is an unverified assumption until it is measured on the
deployed table.

## Lease and failures

One workshop works at a time. The `workshop` lease lasts 15 minutes and is taken for one task. All
tools together get 12 minutes for that task, so the lease needs no renewal. Every write checks the
lease, so a computer that wakes from sleep cannot overwrite newer work.

A task is tried 3 times. It then finishes as failed, and the owner gets a short notice.

## AI tools

| Order | Tool | Command |
|---|---|---|
| 1 | Gemini through Antigravity | `agy --print <prompt> --mode plan --sandbox --print-timeout <limit>` |
| 2 | Claude, Codex, Qwen | Added once each tool's read-only switches are verified |
| 3 | opencode | Added once its read-only switches are verified |

The flags of `agy` were read from `agy --help` on 2027-01-02. Measured on 2027-01-02 with
`agy --print ... --mode plan --sandbox` run once per case:

| Case | Observed behaviour |
|---|---|
| Trivial prompt | Answered in 4 seconds |
| Read a file outside the working directory | Carried out; the tool can read what the owner's account can read |
| Create a file | Denied; headless mode cannot grant the permission |
| Fetch a web page | Not carried out; the tool asked for approval of a plan instead |
| `--disable-slash-commands` with `--mode plan` | `--mode plan` has no effect together with `--disable-slash-commands`, so that flag is not used |

A hostile job text could make local file contents appear in a draft, which is why an answer
containing a secret pattern is refused, and a container is the stronger barrier if this is not
enough.

The first installed tool runs. If it fails, the next one is tried. Each start counts towards a
limit of 5 per UTC day (default). The count is stored before the tool starts, so a crash cannot
reset it. The limit is a stored counter and not a resource governor limit, because the governor
accounts for the watcher's own runs.

## Process limits

| Limit | Value |
|---|---|
| Command | A fixed program and fixed arguments; no shell |
| Working directory | A new empty directory, mode 0700, removed afterwards |
| Environment | `HOME`, `PATH`, `USER`, `LANG` and `XDG_*` only; no AWS or Telegram variable |
| Time | 5 minutes per tool, then the process group is killed |
| Output | 64 KB; a longer answer is refused |

This is not a container. The tool needs `HOME` for its login, so it can read what the owner's
account can read. The sandbox flags of each tool are the only barrier between a hostile job text
and those files.

## Untrusted text

The job text and the profile are data. The prompt places both, encoded as JSON, between markers
that are first removed from the data, and states that nothing between the markers is an
instruction. The answer is untrusted too: it is escaped and sent as plain text, and no answer can
start an action.

## Privacy

| Stored | Never stored or logged |
|---|---|
| Task ID, state, attempts, times | The prompt |
| Name of the tool used | Raw tool output and error output |
| The draft, until delivery or expiry | AI logins, cloud keys, a CV file |

Only the owner's tasks run. The profiles of notification-only users are never sent to an AI tool.

## Known limits

- The stored job text is an excerpt of at most 1 KB, and the profile holds titles, skills,
  languages and similar fields but no work history. The draft must ask for missing facts and never
  invent them.
- Drafts are delivered to Telegram and then deleted from the table, so Telegram holds the only copy.

## What exists today

| Part | State |
|---|---|
| Task record and its stores | Built |
| `/prep` command and delivery of a finished task | Built |
| Draft buttons on alerts and on the `/latest` and `/top` lists | Built |
| `workshop` subcommand, prompt, tool runner, daily limit | Built |
| Start at login | A systemd user unit exists ([runbook](../runbooks/workshop.md)); not enabled on the owner's computer yet |
| Credentials that let the workshop reach the deployed table | A limited identity is not created; it needs the owner's approval. One pass with the administrator's key reached the table on 2027-01-02 |

## Decisions waiting for the owner

| Decision | Default used until the owner says otherwise |
|---|---|
| Credentials for the deployed table | A separate identity limited to this table, in a named local AWS profile. Not created yet |
| AI starts per day | 5, counting fallbacks |
| Work history for cover letters | None; letters carry placeholders |
| Full job text | The stored excerpt only |
| Drafts after delivery | Deleted from the table |
| The AI tool's own web access | Off where the tool allows it |
