# Telegram runbook

Operate the Telegram conversation layer: commands, buttons, application tracking, the notification
layout and the two tick steps that use them. By default the bot polls inside the tick and no public
HTTP ingress is required; [Webhook mode](#webhook-mode) is the optional alternative. Everything here runs against the mock Telegram server in the `development` Compose
profile or against `api.telegram.org` with a real bot token.

## Configuration

The token is read only from the environment variable named by `telegram.token_env`. A `token` key
in a configuration file is rejected as an unknown field. Without a token the `telegram` and `notify`
steps are not registered and the binary still runs.

| Field | Default | Meaning |
|---|---|---|
| `telegram.token_env` | `JOBRADAR_TELEGRAM_TOKEN` | Name of the environment variable holding the bot token |
| `telegram.api_base_url` | `https://api.telegram.org` | Bot API base URL; `http` is accepted only with `providers.allow_private_networks` |
| `telegram.allowed_user_ids` | `[]` | Telegram user IDs allowed to act; when empty, derived from the configured users; without any user it authorises nobody |
| `telegram.admin_user_ids` | `[]` | Telegram user IDs with the admin role; when empty, derived from the configured users |
| `telegram.chat_id` | `0` | Chat for the emergency notice; `0` falls back to the first admin when `users` is set, otherwise to the first allowed user ID |
| `telegram.max_messages_per_tick` | `10` | Upper bound on outbox sends in one tick |
| `telegram.max_notifications_per_user_per_day` | 20 with `users`, otherwise unlimited | Notifications per user and UTC day |
| `telegram.place_photos` | `true` | Attach a Wikimedia Commons lead photo of the job's place above the alert text |
| `providers.user_agent` | `jobradar (job alert bot; personal use; low volume)` | `User-Agent` header of every request to a provider and to Wikipedia; 1 to 200 printable ASCII characters; environment `PROVIDERS_USER_AGENT` |
| `telegram.mode` | `polling` | `polling` or `webhook`; see [Webhook mode](#webhook-mode) |
| `telegram.webhook.listen` | `127.0.0.1:8443` | Address of the webhook listener; opened only by `serve` in `webhook` mode |
| `telegram.webhook.path` | `/telegram/webhook` | The only path the listener answers |
| `telegram.webhook.secret_env` | `JOBRADAR_TELEGRAM_WEBHOOK_SECRET` | Name of the environment variable holding the webhook secret |
| `discovery.user_ids` | `[]` | Users that are matched; when empty, derived from the configured users |
| `discovery.notify_threshold` | `60` | Minimum match score that enqueues a notification, for a user whose own `threshold` is `0` or absent |
| `discovery.max_posting_age_days` | `30` | Maximum posting age in UTC days (`PublishedAt`, else `FirstObservedAt`) for queueing notifications and listing matches; `0` disables the limit |
| `candidate.*` | empty | One user, with the admin role: identity, profile and preferences seeded at start-up |
| `users` | `[]` | Several users with the same fields plus `role`; cannot be combined with `candidate`. See [Several users in one deployment](../architecture/multi-user.md) |

`candidate.user_id` empty disables seeding. When it is set, `candidate.telegram_user_id` must be a
positive integer string and the profile and preferences must pass the domain validators. Seeding is
idempotent: a record is written only when it is missing or differs from the configuration. Null list fields stay
unknown; an explicit `[]` is a known empty list and is treated as an explicit restriction by the
matching engine.

The `candidate` and `users` sections exist because matching, enqueueing and the bot all need a stored user,
profile and preferences, and no other provisioning path is built into this binary.

| Environment variable | Effect |
|---|---|
| `JOBRADAR_TELEGRAM_TOKEN` | Bot token; empty disables both Telegram steps |
| `JOBRADAR_TELEGRAM_API_BASE_URL` | Overrides the base URL |
| `JOBRADAR_TELEGRAM_TOKEN_ENV` | Overrides which variable holds the token |
| `JOBRADAR_TELEGRAM_ALLOWED_USER_IDS` | JSON array of user IDs |
| `JOBRADAR_TELEGRAM_MODE` | Overrides `telegram.mode` |
| `JOBRADAR_TELEGRAM_WEBHOOK_LISTEN`, `JOBRADAR_TELEGRAM_WEBHOOK_PATH` | Override the listener address and path |
| `JOBRADAR_TELEGRAM_WEBHOOK_SECRET_ENV` | Overrides which variable holds the webhook secret |
| `JOBRADAR_TELEGRAM_WEBHOOK_SECRET` | Webhook secret, 1 to 256 characters of `A-Z a-z 0-9 _ -` |

## Commands

Each command answers with exactly one message. Arguments are data: they are validated, clipped to
`ArgumentLimit` runes and escaped, never used as a format string. An unknown command, a plain text
message or a command with a `@botname` suffix resolves to the help text.

| Command | Role | Answer | Writes |
|---|---|---|---|
| `/start`, `/help` | member | Command list | None |
| `/latest` | member | Up to 5 open, non-rejected matches at or above the user's threshold and within `max_posting_age_days`, ordered by posting date newest first | None |
| `/top` | member | Up to 5 highest-scoring open, non-rejected matches at or above the user's threshold and within `max_posting_age_days` | None |
| `/saved` | member | Up to 5 applications in state `saved` | None |
| `/applied` | member | Up to 5 applications in state `applied` | None |
| `/preferences` | member | Read-only preference summary; unset lists read `not stated` | None |
| `/keys [key] [add\|remove\|set\|reset ...]` | member | Current key values, updated key, or the validation rule that failed | The user's own profile or preferences (`ChatKeys`); every tracked source is asked for a re-match |
| `/prep <job id>` | admin | Confirmation, `Already queued for this job.`, cap notice, or `Unknown job.` | One open `prep` task for the sender and job |
| `/companies` | member | Enabled sources with company name and source ID | None |
| `/addcompany <url or provider token> [name]` | admin | Confirmation, or the validation rule that failed | Company if absent, source with a pending baseline, or re-enables a disabled source |
| `/removecompany <provider> <token>` | admin | Confirmation | Source disabled, history kept |
| `/suggest <url or provider:token>` | member | Submitted, already known, or the reason of a refusal | Source candidate pending validation |
| `/approve <source id>` | admin | Activated, or the reason it cannot be | Source activated with a pending baseline |
| `/reject <source id> [reason]` | admin | Rejected, or the reason it cannot be | Source candidate rejected |
| `/sources` | member | Per source: state, baseline, last success, next attempt, failures | None |
| `/stats` | member | Counts of jobs, matches, notifications, applications | None |
| `/health` | admin | Mode, pause flag, last heartbeat, breaker-open sources | None |
| `/budget` | admin | Per resource: used, claimed, limit, percentage; mode | None |
| `/pause [reason]` | admin | `Paused: <reason>` or the failure | Manual pause through the control port |
| `/resume` | admin | `Resumed.` or the failure | Manual release through the control port |

No message shows a job ID, so a draft is normally queued with a button, not by typing `/prep`. An
alert carries `Draft application`. For an admin, `/latest` and `/top` carry one `Draft <n>` button
per listed job, where `<n>` is the job's number in that list, and end with the line
`Draft buttons queue an application draft for that job.` The closest-jobs list, shown when nothing
reaches the threshold, carries no buttons.

When no match reaches the threshold, `/latest` and `/top` answer `No open matches above your threshold.`
followed by `Closest open jobs:` with up to 3 open jobs within `max_posting_age_days`, highest score
first, rejected ones included. Each carries one reason line: `does not fit: <dimensions>` naming every
dimension the match found incompatible, or `score is below your threshold of <n>`. At most 9 jobs are
loaded for this list.

In every job list the title is a link to the posting when the job has a web address.

`/addcompany` and `/removecompany` accept `greenhouse`, `lever`, `ashby`, `workable` and `himalayas` and a token matching
`^[A-Za-z0-9_-]{1,64}$`; the source ID is the lowercased `provider:token` pair. To enable the Himalayas remote job search source driven by `/keys`, run `/addcompany himalayas search` (the name defaults to `Himalayas`; the source is fetched at most once every 4 hours). `/addcompany` also
accepts a supported board URL (`https://boards.greenhouse.io/...`, `https://jobs.lever.co/...`,
`https://jobs.eu.lever.co/...`, `https://jobs.ashbyhq.com/...`, `https://apply.workable.com/...`) as its first argument, and an admin
sending a supported board URL as a plain text message is handled like `/addcompany <url>`.
Re-adding a disabled source re-enables it (`Tracking <id> again.`). `/addcompany` never fetches:
the first sync of the new source is a silent baseline. `/removecompany` sets `enabled` to false and
the state to `disabled` and clears the next attempt; memberships, jobs and matches stay.

The posting date is the one the provider publishes:

| Provider | Field | Source |
|---|---|---|
| Greenhouse | `first_published` | `internal/infrastructure/providers/greenhouse/greenhouse.go` |
| Lever | `createdAt` | `internal/infrastructure/providers/lever/lever.go` |
| Ashby | `publishedAt` | `internal/infrastructure/providers/ashby/decode.go` |
| Workable | `published_on` | `internal/infrastructure/providers/workable/decode.go` |
| Himalayas | `pubDate` | `internal/infrastructure/providers/himalayas/decode.go` |
| RSS and Atom | `pubDate`, or `published` then `updated` | `internal/infrastructure/providers/rss/decode.go` |

A posting older than `discovery.max_posting_age_days` is stored and matched but queues no
notification and is left out of `/latest` and `/top`. Lever's `createdAt` is the creation time of
the posting, so a Lever posting that an employer created long before listing it is treated as old.
A queued notification whose job is no longer active at delivery is not sent and is recorded as
failed, so it is never retried.

`/stats` counts distinct active job IDs across source memberships. A `+` suffix means the scan hit
its bound and the true count is higher. `/budget` shows `percentage = 100 × used / limit` to one
decimal; `n/a` when the limit is zero. `/health` reads the `heartbeat` cursor written by the
heartbeat step, so it reports the last completed tick without launching collection.

### Search keys

Members can read and update their own search keys from Telegram with `/keys`. Values for `add`,
`remove`, and `set` are separated by commas, trimmed to 1 to 80 runes with no control characters,
limited to 60 values per key, and compared case-insensitively.

| Key | Record field | Allowed values |
|---|---|---|
| `titles` | `CandidateProfile.Titles` | Text |
| `levels` | `CandidateProfile.AcceptedSeniorityLevels` | `intern`, `entry`, `junior`, `associate`, `mid`, `senior`, `lead`, `staff`, `principal`, `manager`, `director`, `executive` |
| `skills` | `CandidateProfile.Skills` | Text |
| `countries` | `CandidateProfile.Countries` | Text |
| `places` | `UserPreferences.Locations` | Text |
| `remote` | `UserPreferences.RemotePolicies` | `remote`, `hybrid`, `onsite` |
| `exclude` | `UserPreferences.ExcludedTitleKeywords` | Text |
| `threshold` | `UserPreferences.Threshold` | One number from 1 to 100 (`set` and `reset` only); `reset` returns to the configured value |

Any key changed with `add`, `remove`, or `set` is recorded in `ChatKeys` on that user's profile
or preferences. On start-up, seeding preserves every key listed in the stored `ChatKeys` so
chat changes survive restarts, while keys not in `ChatKeys` continue to follow the configuration
file. `/keys <key> reset` restores the configured value and removes the key from `ChatKeys`.
A command that would leave the key as it is answers `nothing to change in <key>` and records
nothing. Removing the last value of a key leaves that key unstated, which the matcher reads as
not known, never as "accept nothing".

After a change or reset the command sets `RematchAfter` on every enabled source that is not a
candidate, and makes the active ones due at once. It reads the sources page by page, and repeats
the write once when a run changed the source in between. While `RematchAfter` is set, discovery
ignores the source's fetch cache, and after applying the listing it re-evaluates the stored match
of every posting that is still listed, in external-ID order.

| Cost per posting of the pass | When |
|---|---|
| One job read and one match read | Always |
| One match write | The stored match was computed with older keys |
| One event write attempt (`job.matched`) | The posting is not part of the silent baseline and the match is not rejected; a repeated event is refused by its key and ignored |

The pass obeys the per-run allowance: a run that is spent, throttled by the table or close to its
deadline stores the last external ID it finished in `RematchAfter`, and the next run continues
after it. A request made while a pass is running is kept: the pass starts again from the first
posting. When the pass ends the field is cleared and later syncs read no stored job again.

| Case | Result of the re-match |
|---|---|
| Posting first seen after the source's baseline, now at or above the threshold, never alerted | One alert |
| Posting of the silent baseline | Match updated, no alert; `/top` and `/latest` show it |
| Posting already alerted | Match updated, no second alert |
| Posting no longer listed, an alias, or waiting for its first match | Left to the normal sync |

The keys of the configuration file reach stored jobs the same way only when a `/keys` command is
sent; a profile changed in the configuration alone applies to new and changed postings.

## Buttons

| Row | Button | Kind | Payload |
|---|---|---|---|
| 1 | Apply | URL | Application URL, omitted when it is not absolute `http` or `https` |
| 1 | Save | Callback | `save:<job ID>` |
| 1 | Ignore | Callback | `ignore:<job ID>` |
| 2 | Mark as applied | Callback | `applied:<job ID>` |
| 2 | More like this | Callback | `more:<job ID>` |
| 2 | Less like this | Callback | `less:<job ID>` |
| 3 | Draft application | Callback | `prep:<job ID>` |

Callback data is at most 64 bytes; a job ID longer than 56 bytes suppresses the callback buttons.
Apply opens the original application URL, falling back to the canonical URL. No command and no
button submits an application or contacts a recruiter.

| Callback | Effect | Repeated press |
|---|---|---|
| `save`, `ignore`, `applied` | `applications.TransitionBy` then store; a missing application is created as `discovered` first | Same state is a no-op, acknowledged as `Already <state>.` |
| `more`, `less` | One `UserFeedback` per user and job; the latest press wins | Same action ID is a no-op |
| `prep` | Admin only. Queues one open `prep` task for the sender and job, as `/prep` does | Acknowledged as `Already queued for this job.` |
| Forbidden transition | No write | Acknowledged with the reason |
| Unknown or malformed data | No write | Acknowledged with an empty text |

Every callback is answered with `Acknowledge`. The action ID is `telegram/<update ID>/<action>`, so
a replayed update cannot append a second transition.

## Notification layout

`notify.Render` builds the text. The chat ID is filled by the caller. Values appear in this order
and only when known; an unknown value is omitted, never invented.

| Order | Label | Source | Unknown |
|---|---|---|---|
| 1 | `Title` | `job.Title` | Omitted |
| 2 | `Company` | Company argument, else `job.CompanyName` | Omitted |
| 3 | `Location` | `job.Location` | Omitted |
| 4 | `Remote` | `job.RemotePolicy` | Omitted |
| 5 | `Employment` | `job.EmploymentType` | Omitted |
| 6 | `Match` | `match.Score` over 100 | Omitted when the match identifies no job |
| 7 | `Skills` | `job.RequiredSkills` | Omitted |
| 8 | `Experience` | `job.ExperienceMinYears`, `job.ExperienceMaxYears` | Omitted |
| 9 | `Salary` | Disclosed salary components only | Omitted |
| 10 | `Posted` | `job.PublishedAt` as `N days ago (YYYY-MM-DD)`, in UTC calendar days; the date alone when it is after `now` | Replaced by row 11 |
| 11 | `First seen` | `job.FirstObservedAt` in the same form, only when `job.PublishedAt` is absent | Omitted when the observation time is zero |
| 12 | `Why` | `match.Explanation` | Omitted |
| 13 | `Gaps` | `match.MissingSkills` | Omitted |
| 14 | `Photo` | Wikipedia lead image credit and Wikimedia Commons link | Omitted |

When `telegram.place_photos` is enabled and the first entry of `job.Location` (trimmed before the
first comma, excluding empty or `remote` values) resolves to a place on Wikipedia, the notifier
requests the page's free-licence lead image (`pilicense=free`) via
`https://en.wikipedia.org/w/api.php?action=query&format=json&formatversion=2&redirects=1&titles=<place>&prop=pageimages|coordinates|pageprops&piprop=name&pilicense=free&ppprop=disambiguation`
and its Commons thumbnail and attribution via
`https://en.wikipedia.org/w/api.php?action=query&format=json&formatversion=2&titles=File:<pageimage>&prop=imageinfo&iiprop=url|extmetadata&iiurlwidth=960&iiextmetadatafilter=Artist|LicenseShortName|LicenseUrl`.
That takes two requests per place per process (cached in memory up to 64 places), displays the
author and licence credit on the `Photo` line, and any lookup failure, timeout, or missing image
sends the plain alert with no photo.

Wikipedia answers `403` to a request that carries a generic library `User-Agent`: on 2027-01-01
the same lookup returned `403` with `Go-http-client/2.0` and `200` with the default above. The
[Wikimedia User-Agent policy](https://foundation.wikimedia.org/wiki/Policy:Wikimedia_Foundation_User-Agent_Policy)
asks for an informative value with contact information (an email address, a website or a wiki
user) and says a client without one may be blocked without notice. The default names the program
and carries no contact, so that nothing about the operator is sent unless the operator sets
`providers.user_agent`. Whether the default stays accepted is an unverified assumption.

`publishedAt` carries verified provider publication only, so a nil pointer is the mark that the
publication time is unknown. In practice only [Ashby `publishedAt`](https://developers.ashbyhq.com/docs/public-job-posting-api)
supplies it; the [Greenhouse list](https://docs.greenhouse.io/job-board.html) and
[Lever postings](https://github.com/lever/postings-api/blob/master/README.md) do not, and the
provider update time is never shown as a publication time.

Every job-derived string is escaped with `telegram.Escape` and length-limited: 160 runes per value,
8 list items of 40 runes, 1200 runes of explanation. The explanation is trimmed first to keep the
whole text at or below 4095 characters; only if the remaining lines still do not fit are trailing
lines dropped. Trimming happens before escaping, so no entity is ever cut in half.

## Delivery outcomes

The `notify` step lists due outbox items, claims each one, renders from the stored job and match,
and sends. The claim is the conditional in-flight mark; the outcome is written against the claimed
version.

| Send result | Store call | Notification status | Next attempt | Counter |
|---|---|---|---|---|
| Success | `Deliver` | `delivered` with `notifiedAt` | None, item deleted | `Sent` |
| Retry-after or non-permanent error | `Retry` | `pending` | Backoff below | `Retried` |
| Permanent error | `Fail` | `failed` with `notifiedAt` | None, item deleted | `Failed` |
| Uncertain error | `MarkUncertain` | `uncertain` | None, held for review | `Uncertain` |
| Job or match no longer stored | `Fail` | `failed` | None | `Failed` |

A permanent failure is logged once with the notification ID, user ID, job ID and error, never with
the message text, and appends no integration event. The intent stays on the match, so the job is
never enqueued again. An uncertain send is never resent automatically.

Backoff: `delay = min(max(base × 2^(attempts − 1), retry_after), cap)` with `base` 1 minute and
`cap` 1 hour. The ladder is 1, 2, 4, 8, 16, 32, 60, 60 minutes. A `Retry-After` from
[Telegram](https://core.telegram.org/bots/faq) raises the delay but cannot exceed the cap.

## Pacing and budgets

| Bound | Value | Behaviour |
|---|---|---|
| Per-tick messages | `telegram.max_messages_per_tick` | The step stops after that many sends |
| Per-user daily limit | `telegram.max_notifications_per_user_per_day` | The remaining notices of that user wait for the next UTC day |
| Rotation | One message per user per round | The step starts after the user it served last |
| Per-chat spacing | 1 second | An injected sleep waits out the remainder before the next send to the same chat |
| Per-message budget | `discovery.source_budget` | The step stops when `run.Remaining()` is below it |
| Operating mode | `CRITICAL` or `PAUSED` | No ordinary notification is sent; only the emergency notice from the control port goes out |

The [Telegram guidance](https://core.telegram.org/bots/faq) is about one message per second per chat;
excess returns 429, which the retry path handles. Each send counts in `run.Counters.Messages`, which
the runtime commits against the `notifications` resource when that resource is configured.

## Offset and replay

The step reads the stored offset, calls `Poll` with it, handles each update in order and advances the
stored offset to `update ID + 1` after each one. [An update is confirmed only when `getUpdates` is
called with an offset higher than its `update_id`](https://core.telegram.org/bots/api), so a crash
between handling and advancing replays the update. Every handler is idempotent: commands re-read
state, transitions reuse the action ID, and feedback keeps one record per user and job.

`getUpdates` returns at most 100 updates and keeps them for at most 24 hours. A poll error surfaces
and the offset does not move. A reply that cannot be sent also leaves the offset untouched, so the
command is answered again on the next tick.

## Webhook mode

Use polling unless a public HTTPS endpoint already exists. A webhook replaces the outgoing
`getUpdates` call of every tick with incoming requests. It does not make answers faster: updates wait
in memory and the `telegram` step still answers them inside the next tick, under its lease and
reservation. Only `serve` supports this mode; `tick` and the Lambda refuse to start with it because
they have no listener. In `webhook` mode the process never calls `getUpdates`; in `polling` mode it
never opens the listener.

The listener speaks plain HTTP on `telegram.webhook.listen`. It needs a public HTTPS endpoint in
front of it. The reverse proxy or tunnel is the operator's decision and is not provided. It must
forward the path and the `X-Telegram-Bot-Api-Secret-Token` header unchanged. The Compose files do not
forward the webhook variables or publish the port.

Configure `telegram.mode` as `webhook` and the allowed user IDs, then:

1. Set the secret in the variable named by `telegram.webhook.secret_env`, and start `serve` with it.
   Start-up fails and names the variable when the secret is missing or malformed.
2. With the same environment, register the public address:

```sh
jobradar admin telegram-webhook set -url https://bot.example.org/telegram/webhook
jobradar admin telegram-webhook info
```

`set` sends `url`, `secret_token`, `allowed_updates` (messages and callback queries) and
`max_connections` of 1, the parameters the [Bot API documents for `setWebhook`](https://core.telegram.org/bots/api#setwebhook).
One connection makes Telegram deliver updates one at a time, which keeps them in order. Telegram
[repeats a delivery that is not answered with a 2xx status and gives up after a reasonable number of attempts](https://core.telegram.org/bots/api#setwebhook).

`serve` never registers or removes a webhook by itself. To change the secret, restart `serve` with the
new value and run `set` again; deliveries between the two steps are answered 401.

To go back to polling, run `delete` first and then change the mode and restart. Telegram
[does not serve `getUpdates` while a webhook is set](https://core.telegram.org/bots/api), so a polling
process gets no updates until the webhook is deleted.

```sh
jobradar admin telegram-webhook delete
```

| Answer | Reason |
|---|---|
| 200 | Queued, already queued, or dropped because the user is not in `telegram.allowed_user_ids` |
| 400 | The body is not a Telegram update |
| 401 | The secret header is missing or wrong |
| 404, 405 | Another path, or a method other than `POST` |
| 413 | The body is larger than 1 MB (1,048,576 bytes) |
| 429 | More than 5 wrong secrets from one remote address within one minute |
| 503 | 8 requests are already in progress, or the inbox holds 200 updates |

Behind a proxy every request has the proxy's address, so the 429 limit is shared by all senders. A
request with the right secret is never limited, so wrong guesses cannot block Telegram.

Limits of this mode:

- The inbox is memory only. An update acknowledged to Telegram and not yet processed is lost if the
  process stops or dies. Send the command again.
- The offset only moves forward. An update that arrives after a later one was processed, for example a
  retry after a 503, is dropped.

## Authorisation

An update whose user ID is not in `telegram.allowed_user_ids` is skipped without any reply and
without an acknowledgement; the offset still advances and the update is counted in
`Result.Unauthorized`. The domain user for a command is resolved by matching the Telegram user ID
against the configured users; when none matches, the commands that need a candidate answer
`No candidate profile is linked to this Telegram user.`

| Sender | Answer |
|---|---|
| Admin | Every command |
| Member | `Only admins can use this command.` for the admin commands above; every other command uses the member's own data |
| Disabled user, admin or member | `This account is disabled.` for every command and button |

A deployment with an allowlist but no `candidate`, no `users` and no `telegram.admin_user_ids` has no
admin, so nobody can use the admin commands there.

## Tick order

| Position | Step | Control step | Runs while paused |
|---|---|---|---|
| 1 | `control` | Yes | Yes |
| 2 | `telegram` | Yes | Yes |
| 3 | `discovery` | No | No |
| 4 | `notify` | No | No |
| 5 | `workshop` | No | No |
| 6 | `heartbeat` | No | No |

The `telegram` step is a control step so `/resume` works while the system is paused. The emergency
notice is sent by the control port from the emergency pool, once per state change; when a token is
configured it goes to the Telegram client, otherwise to the in-process notifier.

## End-to-end check

`make e2e` runs `scripts/e2e-compose.sh` with the `development` Compose profile and the mock. The
script writes a configuration and a Compose override into a temporary directory, mounts the
configuration at `/etc/jobradar-e2e`, and always runs `down -v` and removes the directory on exit,
including on failure. It uses ports 18082 and 18083 so it cannot collide with `make smoke`.

| Step | Check |
|---|---|
| 1 | `up -d --build --wait` reaches healthy |
| 2 | Two ticks complete and the mock's sent list is empty, so the baseline of `greenhouse:orbit` stayed silent |
| 3 | One new matching job is published with `PUT /_mock/jobs/greenhouse/orbit/3` |
| 4 | Exactly one `sendMessage` appears in `/_mock/sent` within 420 s |
| 5 | After `restart jobradar-dev` and five more ticks the count is still one |
| 6 | `/pause` from user 1001 leaves `admin status` reporting `Paused:true` |
| 7 | `/resume` from user 1001 leaves `admin status` reporting `Paused:false` |
| 8 | `/help` from user 2002 produces no message to chat 2002 after three more ticks |
| 9 | `/sources` from user 1001 reports `baseline: complete` for the seeded board |

The step 4 timeout follows from the scheduler: the high tier base interval is 5 minutes with ±10%
jitter, so the next sync of a seeded high-tier board lands at `5 min × 1.10 = 5.5 min = 330 s` at the
latest. 420 s adds margin for the tick interval and the send. The whole run therefore takes about
seven minutes. Steps 2 and 9 bracket the baseline: silence before the new job is published, and an
explicit `baseline: complete` report afterwards, so no command reply pollutes the step 4 count.

The fixture configures only the `scheduler_invocations` governor limit. The runtime reserves a
worst-case cost of 1 for that resource and 0 for every other configured resource, and the governor
latches a manual pause when a commit reports actual usage above the reservation. Adding a
`jobs_processed`, `http_requests` or `notifications` limit to a configuration therefore pauses the
system on the first tick that does any work.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| No `telegram` or `notify` step in the tick report | The token variable is empty | Export the variable named by `telegram.token_env` |
| Every update is ignored | `allowed_user_ids` is empty or does not contain the sender | Set the allowlist to the real Telegram user IDs |
| Commands answer `No candidate profile is linked` | No `candidate` section, or `discovery.user_ids` does not include the seeded user | Set `candidate.user_id` or add the user to `users`; leave `discovery.user_ids` empty or list the user in it |
| Commands answer `Only admins can use this command.` | The sender is a member, or no admin is configured | Set `role` to `admin` in `users`, or add the ID to `telegram.admin_user_ids` |
| Start-up fails after changing a `user_id` | The Telegram ID is already stored for the former `user_id` | Keep the former `user_id` |
| A new board never notifies | Its first sync is a silent baseline | Wait for the baseline, then publish or change a job |
| Nothing arrives for several minutes | The source is not due until its next attempt | `/sources` shows the next attempt; the high tier base is 5 minutes |
| `429` in the logs | Per-chat pacing exceeded | The retry path honours `Retry-After`; lower `max_messages_per_tick` |
| A notification is `uncertain` | The send outcome was ambiguous | Inspect the chat; uncertain items are never resent automatically |
| `make e2e` fails at step 4 | The board was not seeded or the candidate does not match | Check the fixture configuration and `admin usage` before the teardown removes the stack |
| Every tick reports `skipped_paused` with reason `reservation overrun for <resource>` | A governor limit was added for a resource whose worst-case reservation is 0 | Keep only `scheduler_invocations`, `ticks` and `heartbeats` as limits until the worst-case cost model reserves them |

## Open assumptions

Every row below is an Unverified assumption. Docker is not available in the authoring sandbox, so
the Compose wrapper of `make e2e` was not executed. Every assertion the script makes was executed
against the built binary and the mock server on the host instead, with the script's own fixture
configuration: the silent baseline, one notification 299 s after publishing a new job, no resend
after a process restart, `/pause`, `/resume`, no reply to an unauthorized user, the
`baseline: complete` report, and the Save, repeated Save, malformed and unauthorized callbacks.
`make gate` passes.

| Assumption | Consequence if it does not hold |
|---|---|
| The per-tick message cap of 10, the list limit of 5, the scan bound of 200, the argument limit of 128 runes, the 1 minute backoff base and the 1 hour cap are workable policy values | They need measurement against a real workload; the message budget and retry delay are already listed as unvalidated in the algorithm design |
| The per-message budget may reuse `discovery.source_budget` | A slow send could consume the slice intended for a fetch; give the notify step its own budget if measurements disagree |
| Compose merges the override environment and appends the extra volume, and the container user can read the mounted temporary directory | `make e2e` fails at start-up; mount the configuration through `configs/` instead |
| The mock's `PUT /_mock/jobs/...` fixture title `Junior Engineer` normalises to the `junior` seniority level | The seeded candidate with `accepted_seniority_levels: ["junior"]` scores `25 + 0.5 × 75 = 62.5`, rounded to 63; a different level would fall below the threshold of 60 and no notification would be enqueued |
| `grep`, `sed`, `wc` and `curl` on the host behave as GNU/POSIX utilities | The parsing steps of `make e2e` fail |
| Host ports 18082 and 18083 are free during `make e2e` | The stack cannot publish its ports |
| Trimming the explanation before any other line preserves the useful part of a notification | Very long skill lists or titles could still push trailing lines out; measure with real board text |
| The `admin telegram-webhook` commands were exercised against the mock only, never against Telegram | A difference between the mock and the real API shows up at the first real `set`; `info` then reports what Telegram stored |
