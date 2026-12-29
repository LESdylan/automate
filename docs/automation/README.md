# Automation workflows

Documentation for the seven n8n workflow definitions in `automation/n8n/workflows/`. The contract they
call is `api/openapi.yaml`; the event payloads are `api/schemas/` and `api/examples/`. The design study
behind the integration is [n8n integration](../architecture/n8n.md).

Every statement about a node, a schedule, a retry setting or a credential name on these pages is taken
from the workflow JSON. Every statement about a path, a parameter, a status code or a payload is taken
from `api/openapi.yaml`, `api/schemas/` or `api/examples/`.

## Contents

| Workflow file | Page | Trigger in the file | Backend operations |
|---|---|---|---|
| `01-job-digest.json` | [01-job-digest](01-job-digest.md) | `scheduleTrigger`, days at 08:00 | `listEvents`, `acknowledgeEvents` |
| `02-email-job-ingestion.json` | [02-email-job-ingestion](02-email-job-ingestion.md) | `scheduleTrigger`, every 15 minutes | `ingestJobs`, `proposeSourceCandidates` |
| `03-application-tracker.json` | [03-application-tracker](03-application-tracker.md) | `scheduleTrigger`, every 15 minutes | `listEvents`, `acknowledgeEvents` |
| `04-source-discovery.json` | [04-source-discovery](04-source-discovery.md) | `manualTrigger` | `proposeSourceCandidates` |
| `05-budget-alert.json` | [05-budget-alert](05-budget-alert.md) | `scheduleTrigger`, every 5 minutes | `listEvents`, `acknowledgeEvents` |
| `06-optional-ai-enrichment.json` | [06-optional-ai-enrichment](06-optional-ai-enrichment.md) | `manualTrigger` | `getStatus`, `listEvents`, `submitEnrichment` |
| `07-follow-up-reminders.json` | [07-follow-up-reminders](07-follow-up-reminders.md) | `scheduleTrigger`, days at 09:00 | `listApplications` |

Each page covers purpose, trigger, API operations by `operationId`, input and output schema, credential
setup, retry limits, idempotency strategy, an example request and response, failure behaviour and
resource cost per run and per month.

## Importing the workflows

`scripts/check-n8n.sh` imports all seven files into the pinned community image and requires the output
`Successfully imported 7 workflows`. The command it runs is:

```bash
docker run --rm --network none --entrypoint n8n \
  -e N8N_DIAGNOSTICS_ENABLED=false \
  -e N8N_VERSION_NOTIFICATIONS_ENABLED=false \
  -e N8N_TEMPLATES_ENABLED=false \
  -e N8N_USER_FOLDER=/tmp/n8n \
  -v "$PWD/automation/n8n/workflows:/workflows:ro" \
  n8nio/n8n:3.7.6@sha256:159f0a34add1ebc16dfc788997f2c2d7efafc505527ce735564245520df7d7b4 \
  import:workflow --separate --input=/workflows
```

| Element | Value | Source |
|---|---|---|
| Image | `n8nio/n8n:3.7.6` at digest `sha256:159f0a34add1ebc16dfc788997f2c2d7efafc505527ce735564245520df7d7b4` | `scripts/check-n8n.sh` |
| Command | `import:workflow --separate --input=/workflows` | `scripts/check-n8n.sh` |
| Input mount | `automation/n8n/workflows` read-only at `/workflows` | `scripts/check-n8n.sh` |
| Network | `--network none` | `scripts/check-n8n.sh` |
| User folder | `N8N_USER_FOLDER=/tmp/n8n`, discarded with `--rm` | `scripts/check-n8n.sh` |

The check command is disposable: `--network none`, `--rm` and a temporary `N8N_USER_FOLDER` mean it
validates the export format without contacting a network or touching a real instance. Loading the same
files into a running instance uses the same `import:workflow` command against that instance's user
folder and database.

The repository ships workflow JSON only. It ships no n8n binary, image or source copy; the operator
pulls the upstream image themselves.

## Inactive until configured

| Mechanism | Detail |
|---|---|
| Export flag | Every file carries `"active": false` |
| Enforced by | `scripts/check-n8n.sh` fails with `active must be false` when `.active` is not `false` |
| Credential values | Nodes reference credentials by name only. The check fails with `credential entry carries an id` when a credential object has an `id` |
| Secrets | The check fails with `secret-like string present` when any string in the file matches a token, key or private-key pattern |
| Inbound surface | The check rejects `webhook`, `formTrigger` and `chatTrigger` nodes, and a `wait` node that resumes on a webhook or form |
| Trigger types | Only `n8n-nodes-base.scheduleTrigger` and `n8n-nodes-base.manualTrigger` are accepted |
| Node packages | Only `n8n-nodes-base.*` nodes are accepted |
| Backend address | Every backend URL must contain `$env.JOBRADAR_BASE_URL` |
| Write safety | Every backend `POST` must send an `Idempotency-Key` header and reference a credential |

Activation is a separate, manual step after the environment variables and credentials below exist. No
file in `automation/n8n/workflows/` activates itself.

## Environment variables

Read from the workflow files. `$env.NAME` is the only form used.

| Variable | Used by | Meaning in the file | Fallback in the file |
|---|---|---|---|
| `JOBRADAR_BASE_URL` | all seven | Prefix of every backend URL, for example `={{ $env.JOBRADAR_BASE_URL }}/v1/events` | none |
| `JOBRADAR_DIGEST_FROM` | 01, 05, 07 | `fromEmail` of the `emailSend` node | none |
| `JOBRADAR_DIGEST_TO` | 01, 07 | `toEmail` of the `emailSend` node | none |
| `JOBRADAR_ALERT_TO` | 05 | `toEmail` of the `Send alert` node | none |
| `JOBRADAR_MAILBOX_QUERY` | 02 | Gmail `filters.q` | `'is:unread label:job-alerts'` |
| `JOBRADAR_SHEET_ID` | 03 | Google Sheets `documentId`, mode `id` | none |
| `JOBRADAR_SHEET_TAB` | 03 | Google Sheets `sheetName`, mode `name` | `'Applications'` |
| `JOBRADAR_COMPANY_LIST` | 04 | JSON array of `{provider, token, company_name?}`; the node rejects more than 25 entries | `'[]'`, which the node reports as empty |
| `JOBRADAR_AI_OPT_IN` | 06 | Must equal the string `true`, otherwise the run stops before any request | none, the run stops |
| `JOBRADAR_AI_ENDPOINT` | 06 | URL of the `Call inference` node; empty stops the run | none, the run stops |
| `JOBRADAR_AI_MIN_SCORE` | 06 | Minimum `payload.score` selected for enrichment, parsed as an integer | `'80'` |
| `JOBRADAR_AI_MODEL` | 06 | Model name in the enrichment key and request body | `'approved-free-model'` |

`JOBRADAR_COMPANY_LIST` carries provider and board token pairs, not company records. Use synthetic or
explicitly permitted values in examples and tests.

The check script also sets four n8n variables, listed in the import table above:
`N8N_DIAGNOSTICS_ENABLED`, `N8N_VERSION_NOTIFICATIONS_ENABLED`, `N8N_TEMPLATES_ENABLED` and
`N8N_USER_FOLDER`. They belong to the check run, not to the workflows.

## Credentials

Names are the placeholders in the JSON. Create a credential with exactly that name in the instance;
the exported files contain no value and no credential id.

| Credential name | n8n credential type | Used by | Configuration |
|---|---|---|---|
| `jobradar-bearer` | `httpHeaderAuth` | all seven | Header `Authorization`, value `Bearer <token>`. `api/openapi.yaml` declares `bearerAuth` as `type: http`, `scheme: bearer` |
| `jobradar-smtp` | `smtp` | 01, 05, 07 | SMTP host, port, user and password of the operator's own mail relay |
| `jobradar-mailbox` | `gmailOAuth2` | 02 | OAuth2 access to the one authorized mailbox the operator owns |
| `jobradar-sheets` | `googleSheetsOAuth2Api` | 03 | OAuth2 access to the one authorized spreadsheet |
| `jobradar-ai` | `httpHeaderAuth` | 06 | Authorization header of the explicitly approved inference endpoint |

The backend token is reachable only on a private network. `api/openapi.yaml` states that every
operation requires a bearer token, that there is no public endpoint, and that the token is never
embedded in workflow JSON.

## Checks

Both scripts run from the repository root and change nothing.

```bash
./scripts/check-api.sh
./scripts/check-n8n.sh
```

| Script | Requires | What it verifies |
|---|---|---|
| `scripts/check-api.sh` | `jq`; `docker` for the full lint | Every JSON file under `api/` and `automation/` parses; each `api/examples/<type>.json` validates against `api/schemas/<type>.json`; each schema has `additionalProperties: false`, `properties`, `required` and the 2020-12 `$schema`; the twelve event types listed in `docs/architecture/n8n.md` each have a schema and an example with a matching `type`; the shared envelope fields do not drift; user-scoped events require `user_id` and the others must not carry it; `api/openapi.yaml` is linted with `redocly/cli:2.99.0` at digest `sha256:6f343e8c70bb5a1419abe420ab89f83d644acfbadd9a87ac90fb0699f5ec121b` with `no-invalid-media-type-examples` and `spec-example-values` set to `error` |
| `scripts/check-n8n.sh` | `jq` and `docker` | Exactly the seven expected files exist and parse; the structural rules in the table above; then the pinned n8n image imports all seven and reports `Successfully imported 7 workflows` |

Without `docker`, `check-api.sh` falls back to structural checks of `api/openapi.yaml` and prints that
the full lint needs a host with docker. `check-n8n.sh` has no fallback: it fails when docker is absent.

Neither script is part of `make gate`, which runs `lint` and `test`. Run them explicitly when the
contract or the workflows change.

## Licence

Taken from [n8n integration](../architecture/n8n.md). n8n is distributed under the Sustainable Use
License 1.0. The two sentences that bind this project are quoted verbatim from the licence file:

> "You may use or modify the software only for your own internal business purposes or for non-commercial or personal use."

> "You may distribute the software or provide it to others only if you do so free of charge for non-commercial purposes."

The same file states that files whose names contain `.ee.` are under a separate enterprise license. The
Sustainable Use License is a source-available license, not an OSI-approved open-source license.
Source: https://github.com/n8n-io/n8n/blob/master/LICENSE.md

| Use | Permitted here | Reason |
|---|---|---|
| Self-hosting one instance for the candidate's own job search | Yes | Personal use, first quoted sentence |
| Self-hosting one instance for internal automation of a single organisation | Yes | "own internal business purposes", first quoted sentence |
| Modifying n8n for that internal use | Yes | "use or modify", first quoted sentence |
| Giving a copy away, free of charge, for a non-commercial purpose | Yes | Second quoted sentence |
| Offering the hosted workflow editor to outside customers | No | Providing it to others is granted only free of charge and for non-commercial purposes; a customer-facing hosted editor is outside that grant |
| Selling access, seats or hosted workflows | No | Outside both quoted sentences |
| Redistributing n8n as unrestricted OSI-approved open source | No | The licence is not OSI-approved |
| Enabling a feature implemented in a `.ee.` file | No | Those files carry a separate enterprise license that this project has not obtained |

Consequences for the repository: the project ships workflow JSON and configuration, never an n8n
binary, image or source copy; the operator pulls the upstream image themselves. No `.ee.` feature is
required by any workflow in `automation/n8n/workflows/`.

## Open assumptions

| Assumption | Status | Effect if wrong |
|---|---|---|
| `retryOnFail: true` with `maxTries: 3` and `waitBetweenTries: 2000` means three attempts with a fixed 2000 ms pause, and `maxTries: 1` with `retryOnFail: false` means one attempt | Unverified assumption; the values are in the JSON, the runtime semantics are not verified against n8n documentation | The attempt counts on every page move; the configured values do not |
| `options.response.response.neverError: true` delivers a non-2xx response to the next node as data instead of failing the node, so the retry settings cover node failures such as a transport error or the configured timeout | Unverified assumption | A 429, 503 or 401 would be retried by the node instead of being classified by the following Code node |
| `$getWorkflowStaticData('global')` persists between executions of the same workflow and is lost with the n8n volume | Unverified assumption | Deduplication keys and stored cursors would not survive a restart, and a batch could repeat |
| The running instance allows node expressions to read `$env` | Unverified assumption | Every environment-driven URL and address resolves empty; confirm the instance setting before activating |
| `scheduleTrigger` hours are interpreted in the instance's configured timezone | Unverified assumption | The 08:00 and 09:00 runs happen at a different local time; the interval counts per month are unchanged |
| Importing through the editor produces the same result as `import:workflow --separate` | Unverified assumption | The import path documented above is the one the check script exercises |
| A 31-day month is the planning interval | Follows [cost model](../architecture/cost-model.md), which uses `31 × 24 × 60 = 44,640` ticks per month | Monthly totals scale linearly with the month length |
