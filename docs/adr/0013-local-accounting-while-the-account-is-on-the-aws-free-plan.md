# 0013 Local accounting while the account is on the AWS Free plan

## Status

Accepted

## Context

The production root refused to plan unless `governor.require_snapshot` was `true`. With that setting the governor needs a stored usage snapshot for the current month, built from `GetFreeTierUsage` rows, for every monthly billing-class limit.

Three facts were read from the first target account on 2026-12-30:

| Fact | Evidence |
|---|---|
| The account is on the Free plan, with credits, ending 2027-03-21 | `aws freetier get-account-plan-state` |
| `GetFreeTierUsage` returned zero rows | `aws freetier get-free-tier-usage`; whether it reports usage for an account on this plan is not known |
| With the setting on and no snapshot, the function fails before it polls Telegram | Manual invocation: `missing or misdated snapshot` |

An account on the Free plan is not charged until it is upgraded ([AWS Free Tier](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier.html)). The reference configuration ships no `aws.free_tier.mappings`, because the real service, usage type and unit strings are an unverified assumption until a response contains rows.

## Decision

The production root takes `free_plan`, false by default. When it is true, `config` may leave `governor.require_snapshot` false. The governor then enforces every configured limit from its own ledger.

The owner sets `free_plan=true` only for an account on the Free plan, and sets it back to false, with `governor.require_snapshot` true and the mappings filled, before the account is upgraded or the Free plan ends.

## Consequences

| Effect | Detail |
|---|---|
| Positive | The first deployment runs instead of staying paused on data the account does not provide |
| Positive | The strict rule stays the default, so a root planned without `free_plan` behaves as before |
| Negative | Usage by other workloads in the same account is not seen by the governor while the setting is off |
| Negative | Turning the rule back on is a manual step tied to a date the code does not know |
| Repaired | With the setting on, a missing snapshot used to stop the control step as well as ordinary work, so the watcher could not fetch its first snapshot or answer Telegram. The governor now treats a missing or earlier-month snapshot as paused, not as an error |
| Open | With the setting on, ordinary work pauses at each month change until the provider reports rows for the new month |

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Keep the rule and wait for rows | The watcher does no work, and it is not known that rows will ever appear on this plan |
| Count a missing row as zero usage | A mistyped mapping would read as zero usage for ever, which fails open without notice |
| Remove the rule from the production root | A paid account would then run without account-wide usage data by default |
