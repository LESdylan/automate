# 0009 n8n as an optional pull-based consumer

## Status

Accepted

## Context

n8n is under the Sustainable Use License 1.0: "You may use or modify the software only for your own internal business purposes or for non-commercial or personal use." and "You may distribute the software or provide it to others only if you do so free of charge for non-commercial purposes." Files containing `.ee.` are under a separate enterprise license, and the licence is not OSI-approved (https://github.com/n8n-io/n8n/blob/master/LICENSE.md). The AWS profile has no persistent HTTP endpoint, and a public unauthenticated API is forbidden. n8n has an AWS Lambda node whose operation is invoking a function with AWS credentials (https://docs.n8n.io/integrations/builtin/app-nodes/n8n-nodes-base.awslambda/).

## Decision

n8n is optional, portfolio scope, and never authoritative.

| Element | Decision |
|---|---|
| Direction | n8n pulls `GET /v1/events?after=<cursor>` and acknowledges by advancing its cursor in `SYS/CURSOR#<consumer>` |
| Storage | `EVT` partition, TTL 7 days, cap 10,000 items, oldest dropped at the cap |
| Inbound | Four commands, `ingest`, `source candidates`, `application status`, `run`, authenticated by bearer token on a private network |
| Governance | Every command reserves through the governor; `run` passes through the same scheduler lease; a refusal is final for that run |
| AWS mode | n8n invokes an admin Lambda with IAM credentials through its AWS Lambda node; no public URL |
| Deployment | One replica, one persistent volume, explicit resource limits, editor bound to `127.0.0.1` or reached by port-forward, no queue mode |
| Workflows | Seven definitions, exported inactive, no credential values inside the JSON |
| Licence posture | Personal or internal use only; no customer-facing editor; no redistribution as OSI open source; no `.ee.` feature |

## Consequences

| Effect | Detail |
|---|---|
| Positive | Discovery, scheduling, matching, deduplication, quota enforcement and essential Telegram notifications all run with n8n absent |
| Positive | No inbound path to n8n is required, so it works behind NAT and on a laptop |
| Positive | The governor cannot be bypassed, because n8n holds no database credentials |
| Positive | The outbox is bounded in both time and count, so an absent consumer cannot grow storage without limit |
| Negative | Delivery is at-least-once; a crash between the external effect and the acknowledgement repeats one batch, so consumers deduplicate on `idempotency_key` |
| Negative | An offline consumer loses history: the cap and the TTL reach equilibrium at `10,000 / 7 = 1,428.6` events per day, and above that rate the oldest events are dropped |
| Negative | Polling adds a delay of one workflow schedule interval on top of the tick interval |
| Negative | The licence restricts what the project may ever offer to third parties, which is a product constraint and not only a legal note |

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Push webhooks from the backend to n8n | Needs a reachable n8n endpoint and a public or tunneled ingress; adds an attack surface for no gain over polling |
| n8n as the scheduler or orchestrator | Moves authority outside the governor and duplicates domain logic; the backend must stay autonomous |
| n8n reading and writing the database directly | Bypasses quota enforcement and couples workflows to the storage schema |
| A public unauthenticated API for n8n | Explicitly forbidden; also converts invocation abuse into spend |
| n8n Cloud | A mandatory subscription is forbidden by the constraints |
| Queue mode with Redis and worker replicas | Redis is deferred, the need is unproven, and licence compatibility and cost would both need verification |
| Redistributing n8n alongside the project | The licence is not OSI-approved and distribution is granted only free of charge for non-commercial purposes |
