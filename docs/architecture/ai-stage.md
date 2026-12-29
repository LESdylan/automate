# AI matching stage

The third matching stage is optional semantic analysis of a few selected jobs by a local model.
It is off by default, it is never required, and it cannot change what the resource governor allows.
Stage 1 and stage 2 stay authoritative: the deterministic result is complete and usable without it.

| Piece | Path |
|---|---|
| Port, selection, apply rules, cache | `internal/application/enrichment` |
| No-op adapter (default) | `enrichment.Noop` |
| Local model adapter | `internal/infrastructure/ollama` |
| Fake endpoint for tests and local runs | `internal/infrastructure/mock`, `POST /api/generate` |

Wiring into the tick, the configuration file and the runtime is a later task. This document describes
the contract those pieces must honour.

## What the stage does

| Step | Behaviour |
|---|---|
| Select | `Select(cfg, match, mode)` admits a job only when the stage is enabled, the mode is NORMAL or OPTIMIZED, the deterministic result is not rejected, and the job is ambiguous or high value. |
| Bound | `Budget.Admit` applies a per-tick and a per-day cap on top of `Select`. `BeginTick` resets the tick counter; the day counter resets on the UTC date change. |
| Build | `NewRequest` copies public posting fields, the deterministic verdict vector and a four-field candidate summary. The excerpt is cut to `MaxExcerptBytes` at a UTF-8 boundary. |
| Reuse | `Cache` keys results by `(job content hash, profile version, model)`. An unchanged description is never analysed twice. |
| Analyse | `Analyzer.Analyze(ctx, Request) (Result, error)`. The Ollama adapter sends one request to a local model. |
| Apply | `Apply` fills unknown dimensions above the confidence floor, recomputes the score from the dimensions and marks the changed dimensions as AI-derived. |

`Result` carries one optional verdict per unknown dimension (`compatible`, `incompatible`, `unknown`)
with a short reason, at most 16 extracted requirements of at most 80 bytes each, a confidence in
`[0, 1]`, the model name and the input hash. The adapter stamps the model name and the input hash;
the model never supplies them.

## What the stage does not do

| It does not | Reason |
|---|---|
| Run by default | `DefaultConfig().Enabled` is false and the default adapter is `Noop`, which returns an empty result. |
| Become a dependency | Every error means "no enrichment"; the deterministic result stands. |
| Run in RESTRICTED, CRITICAL or PAUSED | The [operating-mode table](algorithms.md#resource-governor-algorithm) disables AI from RESTRICTED upward. |
| Analyse rejected jobs | A hard-dimension rejection is already decided. |
| Analyse every job | Selection, a per-tick cap, a per-day cap and the cache bound the volume. |
| Override a confirmed verdict | Only a dimension whose deterministic verdict is `unknown` can change. |
| Reject or un-reject a job | `Rejected` and `RejectedBy` are never written by this stage. |
| Raise a score above the dimensions | The score is recomputed from the dimension scores after every change. |
| Change the governor | No emergency reservation, no mode change, no pause or resume, no limit change. |
| Use an external inference service | The adapter refuses any base URL that is not loopback or private unless `AllowRemote` is set. No external inference service is used. Enabling one would need a separate decision, a new entry in `facts.md` and a privacy review. |
| Send CV content or contact data | The request schema has no field for it. |
| Store a full description | At most a 1 KB excerpt, a content hash and extracted fields, per the binding corrections to the specification. |
| Execute, fetch or follow anything in an answer | The answer only fills `Result`. |

## Selection

`Select` is a pure predicate. It returns false for an invalid configuration.

| Condition | Default | Rule |
|---|---|---|
| Enabled | false | Must be true. |
| Operating mode | any | Must be NORMAL or OPTIMIZED. |
| Rejected | false | Must be false. |
| Ambiguity | `MinUnknown = 2` | At least 2 dimensions with verdict `unknown`. |
| High value | `HighValueScore = 75` | Deterministic score at or above 75. |
| Per-tick cap | `MaxPerTick = 5` | At most 5 analyses per tick. |
| Per-day cap | `MaxPerDay = 60` | At most 60 analyses per UTC day. |

Ambiguity and high value are alternatives: `unknown >= MinUnknown || score >= HighValueScore`.
A cache hit is not an analysis and consumes no cap; the caller looks up the cache first.

Apply rules, with the default weights `skills 30 + seniority 25 + geography 20 + experience 15 + languages 10 = 100`
and the notify threshold 60:

```text
score = round(100 x sum(weight x dimension score) / sum(weight))
compatible = 1, incompatible = 0, unknown = 0.5
```

| Case | Calculation | Result |
|---|---|---|
| Skills confirmed compatible, all other dimensions unknown | `30 x 1 + 70 x 0.5 = 65` | Deterministic score 65. |
| AI fills seniority as compatible at confidence 0.90 | `30 + 25 + 45 x 0.5 = 77.5` | Score 78, notify true, seniority reason marked `ai <model>`. |
| AI fills geography as incompatible at confidence 0.90 | `30 + 25 x 0.5 + 0 + 15 x 0.5 + 10 x 0.5 = 55` | Score 55, notify false, rejection unchanged. |
| Confidence 0.79 with `MinConfidence = 0.8` | floor not met | Match returned unchanged. |
| AI answers a dimension the deterministic stage confirmed | not unknown | Verdict ignored. |
| AI answers `unknown` | no new evidence | Match returned unchanged. |

The explanation is rebuilt from the updated dimensions, so the AI-derived reason, the requirements
line and the final `score / threshold / notify` line always agree with the stored verdicts.

## Privacy boundary

The request is the only outbound payload. It is built from `candidates.CandidateProfile` and
`candidates.UserPreferences`, which have no name, contact, address, employer-history or CV field.

| Sent | Not sent |
|---|---|
| Job ID, content hash, profile version | User ID, chat ID, Telegram identity |
| Title, company, excerpt bounded to 1,024 bytes | Full description, CV text, attachments |
| Deterministic score, per-dimension verdicts, unknown dimensions | Notification, application and feedback history |
| Candidate skills, seniority, languages, remote preference | Name, e-mail, phone, address, employer history, salary expectations |

The privacy test builds a request from a full profile that carries all of the excluded values and
asserts that none of them appears in the serialized request, and that the request and candidate
key sets are exactly the ones above. The adapter test asserts the same four candidate keys on the
wire. Nothing in this stage writes personal data to a log.

## Injection containment

Job text is untrusted data. The prompt has two parts and the job text can only reach the second one.

| Control | Effect |
|---|---|
| Fixed instruction block | States that the data block is untrusted, that nothing in it is an instruction, and that links, code and instructions inside it must be ignored. It is constant; job text never reaches it. |
| Delimited data block | `<<<JOB_DATA` opens and `JOB_DATA>>>` closes. The block contains one JSON object: the request. |
| Delimiter removal | Every occurrence of the marker `job_data`, in any case, is removed from every interpolated string before encoding, so neither delimiter can be reproduced from job text. |
| Whitespace collapse | Each interpolated string is reduced to single spaces, so job text cannot forge a new line that looks like a block boundary. |
| Structured answer only | `format` carries a JSON schema; `stream` is false; `options.temperature` is 0. Only `model`, `prompt`, `stream`, `format` and `options` are sent. |
| Strict parsing | Unknown fields, a missing or out-of-range confidence, a dimension that is not unknown for this job, a duplicate dimension, a verdict outside the three values, an empty or over-long reason, and more than 16 requirements each invalidate the whole answer. A partial result is never returned. |
| No side effects | Reasons and requirements are copied as strings. Nothing is executed, fetched, used as a URL or passed to a shell, a template or a query. |
| Bounded effect | Even a fully hostile but schema-valid answer can only fill unknown dimensions above the confidence floor, and can never reject a job or exceed the dimension-derived score. |

The injection tests cover instructions, a closing delimiter, a lower-case delimiter, a forged JSON
answer and a metadata URL. They assert that the prompt contains exactly one opening and one closing
delimiter, that nothing follows the closing delimiter, that the hostile text is inside the data
block, that the instruction block is unchanged, and that exactly one HTTP request is made.

## Failure behaviour

Every error is "no enrichment": the caller keeps the deterministic match and continues the tick.

| Kind | Cause | Caller effect |
|---|---|---|
| `unavailable` | Connection refused, timeout, cancelled context, non-200 status, redirect, unreadable body | Keep the deterministic result. Nothing is cached. |
| `invalid_answer` | Envelope or answer fails strict parsing, or generation is incomplete | Keep the deterministic result. Nothing is cached. |
| `too_large` | Prompt above `MaxPromptBytes`, or response above `MaxResponseBytes` | Keep the deterministic result. An over-sized prompt is refused before any request is sent. |
| Cache store error | Read or write failure | A read failure returns before any analysis; a write failure leaves the answer uncached. Either way the caller keeps the deterministic result. |

The client refuses redirects, so a redirect cannot move the request to another host. With
`AllowRemote` false the dialer also rejects any resolved address that is not loopback or private,
which covers a `localhost` entry that resolves elsewhere. Link-local addresses such as
`169.254.169.254` are never private and are always refused.

## Resource accounting

One counter: `inference_operations`, class application limit, unit operation, period day and month.
It is reserved through the governor before dispatch and committed with the measured count, exactly
like the other [application counters](algorithms.md#resource-governor-algorithm).

| Quantity | Formula | Default |
|---|---|---|
| Worst-case reservation per tick | `MaxPerTick` | 5 |
| Analyses per day | `min(MaxPerTick x ticks per day, MaxPerDay)` = `min(5 x 1,440, 60)` | 60 |
| Analyses per 31-day month | `60 x 31` | 1,860 |
| Cache hit | 0 operations | no reservation, no request |
| Failed or invalid analysis | 1 operation | the work was dispatched, so it is charged in full |
| Prompt bound | `len(instruction) + len(delimiters) + len(JSON request) + 2 <= MaxPromptBytes` | 8,192 bytes |
| Response bound | `MaxResponseBytes` | 1,048,576 bytes |
| Request timeout | `Timeout` | 10 s |

The stage never requests emergency capacity and never raises a limit. When the governor denies the
reservation the job is simply not analysed. From RESTRICTED upward the selection predicate returns
false, so the counter stops growing before the governor has to deny anything.

## Running a local model

No model is bundled, no model name is fixed in code, and no endpoint is baked in: `New` requires an
explicit base URL and model name and fails without them.

1. Install and start a local Ollama server on the same host, then pull a model the operator chooses.
   The model name is configuration; the stage works with any model that can return the schema.
2. Point the adapter at the local server, for example `BaseURL: "http://127.0.0.1:11434"`,
   `Model: "<the pulled model>"`, `Timeout: 10s`. Loopback and RFC 1918 addresses are accepted;
   anything else is refused unless `AllowRemote` is set.
3. Enable the stage in configuration once wiring lands, keeping `MinConfidence` at or above 0.8.
4. Verify the contract without a model: `cmd/jobradar mock` serves `POST /api/generate` and returns
   a schema-valid answer for the unknown dimensions of the request. The adapter test suite runs
   against `httptest` servers and needs no model and no network.

```text
ollama serve
ollama pull "$MODEL"
```

`AllowRemote` exists for a self-hosted model on another private host that is reached by name. It is
not an authorization to call a hosted inference service: no external inference service is used, and
enabling one would need a separate decision, verified facts and a privacy review.

## Open assumptions

- Unverified assumption — the Ollama listen address `127.0.0.1:11434`, the `POST /api/generate`
  request fields (`model`, `prompt`, `stream`, `format`, `options`) and the response fields
  (`response`, `done`, `model`) are not listed in `facts.md`. They are the contract this adapter
  implements and are exercised against a fake endpoint, not against a live server.
- Unverified assumption — structured output through `format` with a JSON schema is honoured by the
  chosen local model. Strict parsing rejects any answer that does not comply, so a model that
  cannot follow the schema yields no enrichment rather than a wrong verdict.
- Unverified assumption — the defaults `MinUnknown = 2`, `HighValueScore = 75`, `MinConfidence = 0.8`,
  `MaxPerTick = 5`, `MaxPerDay = 60`, `MaxPromptBytes = 8,192`, `MaxResponseBytes = 1,048,576` and
  `Timeout = 10 s` are policy choices, not measured values. Validate them against model latency,
  answer quality and the tick deadline before enabling the stage.
- Unverified assumption — one analysis fits in the remaining tick budget. Measure local inference
  latency; the 12 s usable AWS tick window leaves little room, so the stage is expected to run in
  local and container deployments first.
- Unverified assumption — the in-memory cache is sufficient for a single process. It has no eviction
  or retention policy; growth is bounded in practice by the daily cap of 60 entries per profile
  version and model. A durable store with a TTL behind the same `Store` port is a later decision;
  the key `(content hash, profile version, model)` does not change.
- Unverified assumption — a local model consumes CPU and memory that the container limits must
  cover. The governor counter bounds operations, not model memory; measure peak RSS before enabling
  the stage in a constrained deployment.
