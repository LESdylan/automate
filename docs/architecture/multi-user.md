# Several users in one deployment

One deployment serves up to 50 configured users. Each board is fetched once per sync; matching,
notifications and application tracking are separate for each user. `configs/jobradar.multi-user.json`
is a complete fictional example.

## Global and per-user pipelines

```mermaid
flowchart LR
  subgraph Global
    D[Source discovery] --> F[Fetch each board once]
    F --> N[Normalise and deduplicate]
    N --> J[(Jobs)]
  end
  subgraph User[Per enabled user]
    P[Prefilter] --> B{Match budget left}
    B -->|yes| E[matching.Evaluate]
    B -->|no| L[Later tick]
    E --> M[(Matches)]
    M --> O[(Outbox)]
    O --> S[Send, in rotation, within the daily limit]
  end
  J --> P
```

| Pipeline | Work | Owner |
|---|---|---|
| Global | Source discovery, collection, normalisation, deduplication, storage of jobs | No user |
| Per user | Matching, preferences, feedback, ranking, notifications, applications | One `user_id` |

Users, profiles and preferences are loaded once per tick and shared by all sources of that tick.

## Configuration

| Rule | Behaviour |
|---|---|
| `users` | Array of entries with the fields of `candidate` plus `role`, `admin` or `member` |
| `candidate` alone | Treated as one user with the `admin` role |
| Both blocks | Configuration error |
| Uniqueness | `user_id` and `telegram_user_id` must be unique; a `chat_id` cannot belong to another user |
| Size | At most 50 users |
| `discovery.user_ids` empty | Derived: every configured user |
| `telegram.allowed_user_ids` empty | Derived: the Telegram ID of every configured user, in polling and webhook mode |
| `telegram.admin_user_ids` empty | Derived from the `admin` role. When set together with `users`, it must name exactly the admins |
| Start-up | User, profile and preferences are created, or updated when the configuration changed. Unchanged records are not written |

With a single `candidate` and an explicit allowlist that omits it, the candidate is not made an admin.

## Authorisation

The command and callback tables in `internal/application/bot/authorization.go` are the only dispatch
path. Each entry has a role, and one check compares it with `telegram.admin_user_ids` before the
handler runs. An entry without a role is refused to everyone.

| Command or button | Role | Data it uses |
|---|---|---|
| `/start`, `/help` | member | None |
| `/latest`, `/top` | member | Own matches |
| `/saved`, `/applied` | member | Own applications |
| `/preferences` | member | Own preferences |
| `/stats` | member | Own counts and the shared job count |
| `/companies` | member | Shared list of boards |
| `/sources` | member | Shared source state; source candidates are listed for admins only |
| `/suggest` | member | Adds a pending candidate; it collects nothing until an admin approves it |
| `/addcompany`, `/removecompany` | admin | Shared sources |
| `/approve`, `/reject` | admin | Shared source candidates |
| `/health`, `/budget` | admin | System state and governor usage |
| `/pause`, `/resume` | admin | System state |
| Buttons `save`, `ignore`, `applied` | member | Own application |
| Buttons `more`, `less` | member | Own feedback |

A member who sends an admin command receives `Only admins can use this command.` and nothing changes.

## Isolation

The user of a request comes only from the Telegram sender ID. The Telegram user ID is compared first;
the chat ID is used only when exactly one user has it. Callback data holds an action and a job ID,
never a user ID, so forged data can only create or change records of the sender.

| Guarantee | Test |
|---|---|
| Every registered command and button has the expected role, and the help text lists every command | `TestAuthorizationTableIsComplete` |
| A member cannot run an admin command, including with other spellings | `TestRolesAreEnforced`, `TestMemberCannotReachAdminCommandsByVariation` |
| No command shows or changes records of another user | `TestCommandsNeverTouchAnotherUser`, `TestSavedListsShowOnlyTheSendersJobs` |
| No button changes records of another user, with forged data | `TestForgedCallbacksNeverTouchAnotherUser` |
| A shared chat ID never selects another account | `TestSharedChatIDNeverSelectsAnotherAccount`, `TestAmbiguousChatIDSelectsNoAccount` |
| Each user receives only the job that fits, once, also after a restart | `TestThreeUsersOnOneBoardEachReceiveTheirJobOnce` |
| Three users cause as many provider requests as one | `TestUsersShareOneFetchPerBoard` |
| The derived allowlist and roles apply in webhook mode | `TestDerivedAllowlistAndRolesReachTheWebhook` |

Jobs are shared. A sender who knows a job ID can save that job in their own list even if it was never
matched for them; the title and company then appear in that list. This reveals nothing about who else
has the job.

## Prefilter

`matching.Prefilter` is built once per tick and user from the hard constraints: seniority, category and
title, remote policy, and place. It runs before `matching.Evaluate`.

| Rule | Behaviour |
|---|---|
| Safety | It skips a job only when `Evaluate` would reject it. An unknown value on either side is kept |
| Partial | Some rejected jobs still reach `Evaluate`, for example on languages |
| Storage | A skipped pair stores no match. A match that already exists and is out of date is evaluated again, so it becomes rejected |
| Scope | Active when `users` is set. A single `candidate` keeps storing its rejected matches |

`TestPrefilterNeverSkipsAnAcceptableJob` compares both functions on generated data with a fixed seed:
300 profiles, 200 jobs and 4 matching configurations.

Measured effect for 500 generated jobs and 50 users, on an Intel Core i5-13600KF, linux/amd64:

```sh
go test -run '^$' -bench BenchmarkMatchUsers -benchmem -count 3 ./internal/domain/matching
```

| Variant | Time per run, 3 counts | Evaluations | Memory | Allocations |
|---|---|---|---|---|
| `evaluate-only` | 229.6, 230.1, 225.2 ms | 25,000 | 114.9 MB | 5.15 million |
| `prefilter` | 20.8, 20.8, 20.8 ms | 1,145 | 8.24 MB | 0.433 million |

The benchmark covers computation only, without storage. The gain depends on how selective the profiles
are: here each user accepts 2 of 5 levels, 2 of 8 titles and 1 of 5 countries.

## Budgets

| Setting | Default with `users` | Behaviour when spent |
|---|---|---|
| `discovery.max_matches_per_user_per_tick` | 200 | The source stays pending and the remaining jobs are matched on a later tick. Other users continue |
| `telegram.max_notifications_per_user_per_day` | 20 | Notices stay in the outbox until the next UTC day, or until they expire. Other users continue |

A negative value is an error. With a single `candidate`, both are unlimited unless set to a positive
value. With `users`, `0` selects the default.

The `notify` step sends one message per user per round, starting after the user served last. The last
served user is stored in the cursor `notify/rotation` and the daily count in `notify/day/<user_id>`, so
both survive a restart. Successful and uncertain sends count; failed and retried sends do not. A daily
count that cannot be read blocks that user and is logged.

## Disabled users

A user with `enabled` false is not matched, costs no AI request and receives no notification. Every
command and button answers `This account is disabled.`, also for an admin. Notices already in the
outbox wait and are sent if the user is enabled again before they expire.

## Operating notes

| Topic | Behaviour |
|---|---|
| New or re-enabled user | Receives jobs that are observed or changed afterwards, not the existing backlog |
| Removed user | Receives nothing; the stored records are kept |
| `user_id` | Keep it stable. Stores enforce a unique Telegram ID, so giving an existing Telegram ID to a new `user_id` fails at start-up |
| System notices | Sent to `telegram.chat_id`, or to the first admin when it is `0` |
| HTTP automation | Acts as the first admin in the configuration |
| `threshold` | Minimum match score that enqueues a notification for this user, shown by `/preferences`. When it is `0` or absent, `discovery.notify_threshold` applies |

## Not provided

| Item | Current state |
|---|---|
| Self-service sign-up | Users are added in the configuration file, followed by a restart |
| Sources per user | All users share the same boards; preferences and profiles select the jobs |
| Web login | Telegram is the only user interface |

## Open assumptions

| Unverified assumption | Consequence if it does not hold |
|---|---|
| The limits of 50 users, 200 matches per tick and 20 notifications per day suit real use | Change the two budgets in the configuration; the user limit is a constant |
| Few notices wait for disabled or spent users | The step reads waiting notices page by page on each tick, so a large backlog costs store reads |
