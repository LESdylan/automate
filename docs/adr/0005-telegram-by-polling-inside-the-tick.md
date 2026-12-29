# 0005 Telegram by polling inside the tick

## Status

Accepted

Status update 2026-12-29: [webhook mode](../runbooks/telegram.md#webhook-mode) exists for `serve`; polling remains the default.

## Context

Telegram is the primary interface and the MVP has no public HTTP ingress. `getUpdates` "will not work if an outgoing webhook is set up"; an update is confirmed when `getUpdates` is called with an `offset` higher than its `update_id`; `limit` is 1-100; updates are kept at most 24 hours (https://core.telegram.org/bots/api). Telegram allows about 1 message per second per chat, 20 per minute in a group and about 30 per second in bulk, and returns 429 on excess (https://core.telegram.org/bots/faq). A webhook would need a reachable endpoint and would convert rejected requests into billed invocations.

## Decision

Poll `getUpdates` inside the tick, at step 5, before any fetching.

| Element | Rule |
|---|---|
| Offset | Persisted in `SYS/TG#OFFSET`; advanced only past handled updates |
| Authorization | Allowlisted user identifiers only; all other senders are ignored without a reply |
| Mode | Polling and webhook are never enabled together |
| Command latency | Answered within one tick, so up to 60 s at `rate(1 minute)` |
| Paused behaviour | A paused tick still polls, so `/pause` and `/resume` remain reachable |
| Delivery | Notifications go through the `OUTBOX` partition, at most 1 per second per chat, capped per tick, deleted on delivery |
| Baseline | The first sync of a source is silent, so no historical flood occurs |
| Buttons | Apply opens the employer URL; Save, Ignore, Applied, More like this and Less like this record state. Nothing is ever submitted automatically |

Commands: `/start`, `/help`, `/latest`, `/top`, `/saved`, `/applied`, `/preferences`, `/companies`, `/addcompany`, `/removecompany`, `/sources`, `/stats`, `/health`, `/budget`, `/pause`, `/resume`.

## Consequences

| Effect | Detail |
|---|---|
| Positive | No public endpoint, no webhook secret to manage, no ingress cost |
| Positive | Replayed updates are harmless because the offset is persisted and commands are idempotent |
| Positive | A stranger messaging the bot produces no reply and no work |
| Positive | Polling cost is one `getUpdates` call per tick, inside the reservation already taken |
| Negative | Command latency is up to one interval, up to 60 s; this is stated plainly rather than presented as interactive |
| Negative | Updates older than 24 hours are lost if the system is down for longer |
| Negative | The 1 message per second per chat limit caps how many matches can be announced in a 12 s tick, so the outbox carries the remainder |

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Telegram webhook to a Lambda function URL | Requires public ingress, authenticates by a secret header, and bills every rejected request; deferred |
| Webhook to an always-on container | Requires a continuously running machine, which the AWS profile forbids |
| A dedicated polling process | A second schedule and a second reservation for the same work; it would also race the tick on the offset |
| Polling outside the tick on a faster timer | Multiplies invocations without improving discovery, and bypasses the worst-case reservation |
| Email or a web dashboard as the primary interface | Adds a service and a credential surface for no MVP benefit |
