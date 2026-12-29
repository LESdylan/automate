# Fly.io evaluation

Status: evaluated, not adopted. No Fly.io configuration exists in this repository and nothing
is deployed there.

The question is whether Fly.io could host JobRadar42 at zero recurring cost with a hard
spending cap, as an alternative to the AWS serverless deployment or a personal machine.

## What was read

Source: the Fly.io pricing page, <https://docs.fly.io/about/pricing>, read on 2026-12-29.
Every figure below comes from that page as it stood that day. Prices change; reread the page
before acting on any of them.

| Item | Stated on the page |
|---|---|
| New accounts | Start on a Free plan with USD 1 of credit, no credit card, expiring after 7 days |
| Continuing after the trial | Requires adding a credit card |
| Free plan limits | Up to 3 Machines (no performance Machines) and 5 GB of volumes |
| Older accounts | Organizations on plans discontinued in October 2024 keep the free allowances of those plans; the page does not list them |
| Smallest Machine (shared-cpu-1x, 256 MB) | USD 2.19 per month, billed by the second while running |
| Stopped Machine | Only its root file system is billed, USD 0.15 per GB per month |
| Volumes | USD 0.15 per GB per month of provisioned capacity, attached or not |
| IP addresses | Shared IPv4 and IPv6 free; dedicated IPv4 USD 2 per month |
| Outbound data | USD 0.02 per GB in North America and Europe; inbound free |
| Managed Postgres | From USD 4 per month |

Not stated on that page, and therefore unverified here:

- any standing monthly free allowance for accounts created today,
- any waiver of small invoices,
- any spending limit, budget or hard cap that stops resources when a threshold is reached.

## How JobRadar42 would run there

Two shapes fit the existing container image without code changes.

| Shape | What runs | Estimate from the figures above |
|---|---|---|
| Always-on server | One shared-cpu-1x 256 MB Machine running `serve`, one 1 GB volume for SQLite | 2.19 + 0.15 = USD 2.34 per month, plus outbound data |
| Scheduled one-shot | A Machine started on a schedule to run `tick`, stopped otherwise, one 1 GB volume | Running seconds at the per-second rate, plus 0.15 for the volume, plus the stopped root file system |

The scheduled shape depends on a way to start a Machine every minute. This evaluation did not
verify that Fly.io offers a schedule at that granularity, so its cost is not estimated further.

Outbound data is what the service sends: its requests to job boards and its Telegram messages.
Job board responses are inbound, which the page says is free. Outbound volume is not estimated
here.

## Assessment against the project's priorities

| Priority | Finding |
|---|---|
| Zero recurring cost | Not met on what the page states. The only free amount described for a new account is a one-week USD 1 trial |
| Cost predictability | Good for the always-on shape: one fixed-size Machine and one fixed-size volume have a known monthly ceiling |
| Hard spending cap | Unverified. The page describes no cap. A card on file means usage beyond the estimate is billed |
| Governor compatibility | The resource governor works unchanged on SQLite. No provider usage adapter exists for Fly.io, so effective usage would rest on local accounting alone |
| Operations | Simpler than a personal Kubernetes cluster; comparable to Compose on a rented host |
| Portability | The image runs as is. Platform configuration (`fly.toml`, volume, secrets) is not written and not tested |

## Decision

Fly.io is not a zero-cost target and is not built. It remains a reasonable low-cost option,
about USD 2.34 per month on the figures above, for someone who accepts a small fixed bill and
does not want to run a machine at home or keep an AWS account inside its free allowances.

Before adopting it, verify on official pages or in an account:

1. whether a spending limit exists that stops Machines, not just alerts;
2. the current free allowance, if any, for the account's plan;
3. whether a per-minute schedule is available, or accept the always-on shape;
4. volume durability and backup behaviour for the SQLite file.

If those checks pass, the work is a `fly.toml`, one volume, the Telegram token as a platform
secret, and a runbook. No application change is expected.
