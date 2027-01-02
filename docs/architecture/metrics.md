# Metrics

Optional Prometheus-compatible metrics for `serve`, implemented in `internal/infrastructure/metrics` with no third-party dependency. The only import outside the standard library is `internal/domain/scheduling`, for the operating mode constants. The package is off by default: nothing registers a family, serves an endpoint or opens a socket until a caller does so. `internal/runtime` wires it into `serve` behind `metrics.enabled`, which defaults to false; the package still does not import the runtime or the HTTP server. See [Runtime wiring](#runtime-wiring).

## Families

`Standard(reg)` registers the 17 project families and returns a struct of handles. `NewRegistry()` always registers one further family, the overflow counter, so a scrape is never empty.

| Family | Type | Labels | Meaning |
|---|---|---|---|
| `jobradar_ticks_total` | counter | `outcome` | Ticks by outcome |
| `jobradar_tick_duration_seconds` | histogram | none | Wall-clock duration of one tick |
| `jobradar_step_duration_seconds` | histogram | `step` | Duration of one tick step |
| `jobradar_operating_mode` | gauge | `mode` | 1 for the active mode, 0 for every other mode; all five series are created at 0 by `Standard` |
| `jobradar_governor_used` | gauge | `resource`, `period` | Units consumed in the period |
| `jobradar_governor_claimed` | gauge | `resource`, `period` | Units claimed: used plus outstanding reservations |
| `jobradar_governor_limit` | gauge | `resource`, `period` | Configured limit of the resource in the period |
| `jobradar_reservations_total` | counter | `outcome` | Governor reservations by outcome |
| `jobradar_fetches_total` | counter | `provider`, `outcome` | Provider fetches |
| `jobradar_fetch_bytes_total` | counter | `provider`, `direction` | Bytes transferred per provider and direction |
| `jobradar_jobs_processed_total` | counter | `provider`, `result` | Jobs by processing result |
| `jobradar_matches_total` | counter | `result` | Matching outcomes |
| `jobradar_notifications_total` | counter | `outcome` | Notification delivery outcomes |
| `jobradar_outbox_depth` | gauge | none | Notifications waiting in the outbox |
| `jobradar_telegram_updates_total` | counter | `kind`, `authorisation` | Telegram updates by kind and authorisation decision |
| `jobradar_api_requests_total` | counter | `operation`, `status_class` | API requests by operation and response status class |
| `jobradar_build_info` | gauge | `version` | Always 1, carries the build version |
| `jobradar_metrics_overflow_total` | counter | none | Samples redirected to an overflow series |

The gauge trio follows the governor model in `decisions.md`: `claimed = used + outstanding reservations`, and the safety cutoff is 90% of the limit with an emergency pool up to 95%. The mode gauge follows the same source: NORMAL below 50%, OPTIMIZED 50-70%, RESTRICTED 70-80%, CRITICAL 80-90%, PAUSED at 90% and above.

Histogram buckets are seconds. The largest tick bucket is the tick deadline, 15 s - 3 s = 12 s, from `decisions.md`.

| Histogram | Buckets | Sample lines per series |
|---|---|---|
| `jobradar_tick_duration_seconds` | 0.25, 0.5, 1, 2, 4, 6, 8, 10, 12 | 9 finite + `+Inf` + `_sum` + `_count` = 12 |
| `jobradar_step_duration_seconds` | 0.01, 0.05, 0.1, 0.25, 0.5, 1, 2, 4, 8 | 9 finite + `+Inf` + `_sum` + `_count` = 12 |
| Any family registered with no bucket list | 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10 | 11 finite + `+Inf` + `_sum` + `_count` = 14 |

Bucket bounds are sorted and deduplicated at registration; `NaN` and infinities are rejected because `+Inf` is added by the exposition. The bucket boundaries themselves are proposals, listed in Open assumptions.

## Labels

The registry validates the grammar of metric and label names, not their meaning. The vocabulary below is the project contract: a family outside it must not be registered, and a value outside it must not be passed.

| Label | Values used by the project |
|---|---|
| `provider` | `greenhouse`, `lever`, `ashby` |
| `outcome` | Enumerated result of an operation, for example `ok`, `error`, `timeout`, `refused`, `committed`, `released`, `expired`, `sent`, `failed` |
| `mode` | `NORMAL`, `OPTIMIZED`, `RESTRICTED`, `CRITICAL`, `PAUSED`, taken from `internal/domain/scheduling` |
| `step` | Tick step name: `control`, `usage`, `telegram`, `discovery`, `ai`, `notify`, `workshop`, `heartbeat`; any other name is folded to `other` |
| `resource` | Governor resource name from configuration, for example `ticks`, `heartbeats`, `scheduler_invocations` |
| `period` | `day`, `month` |
| `class` | Governor resource class: billing quota, service limit, local limit, application limit, external API limit |
| `method` | HTTP method of an outbound request |
| `status_class` | `2xx`, `3xx`, `4xx`, `5xx`, `other` |
| `direction` | `in`, `out` |
| `result` | Jobs: `new`, `updated`, `unchanged`, `duplicate`, `expired`, `skipped`. Matches: the matching outcome |
| `kind` | Telegram update kind, for example `command`, `message`, `callback` |
| `authorisation` | `allowed`, `ignored` |
| `operation` | API operation name, for example `list_jobs`, `run`, `pause` |
| `version` | Build version string supplied by the caller |

`class` and `method` are reserved for families added later; no standard family uses them yet. `le` is rejected as a label name on a histogram because the exposition owns it. Names must match `[a-zA-Z_:][a-zA-Z0-9_:]*` for metrics and `[a-zA-Z_][a-zA-Z0-9_]*` for labels, a leading `__` is rejected, and duplicate label names are rejected.

## Cardinality rule

| Rule | Value | Behaviour |
|---|---|---|
| Label combinations per family | 200 by default, `MaxSeries(n)` | The 201st distinct combination is not stored |
| Overflow series | One per family, every label value `other` | Samples beyond the limit are added to it |
| Overflow counter | `jobradar_metrics_overflow_total` | Incremented once per redirected sample, not per lookup |
| Label value length | 64 bytes by default, `MaxLabelValueBytes(n)` | Truncated at a UTF-8 rune boundary, so two values sharing the allowed prefix become one series |
| Wrong number of label values | Fewer or more values than declared | Redirected to the overflow series on a labelled family; ignored on a family without labels |

The bound is a hard ceiling, not a target: 18 families x (200 + 1) = 3,618 series at most, whatever a caller passes. The natural cardinality is far below it.

| Family | Formula | Series |
|---|---|---|
| `jobradar_fetch_bytes_total` | 3 providers x 2 directions | 6 |
| `jobradar_jobs_processed_total` | 3 providers x 6 results | 18 |
| `jobradar_operating_mode` | 5 modes | 5 |
| `jobradar_governor_used`, `_claimed`, `_limit` | resources x 2 periods each | 6 per resource across the three gauges |
| `jobradar_telegram_updates_total` | update kinds x 2 authorisation values | 2 per kind |
| `jobradar_api_requests_total` | operations x 5 status classes | 5 per operation |
| `jobradar_build_info`, `jobradar_outbox_depth`, `jobradar_tick_duration_seconds`, `jobradar_metrics_overflow_total` | one series each | 1 each |

Registration is idempotent and never panics. Registering a name twice with the same type, label names and buckets returns the same family; a different type, label set or bucket list returns an error. The help text of the first registration wins. A handle whose registration failed is inert: `With`, `Add`, `Inc`, `Set` and `Observe` do nothing.

Every operation is safe for concurrent use. Counters and gauges use atomic compare-and-swap on the value bits, histograms use atomic bucket counters. After the first use of a label combination the hot path allocates nothing: `TestHotPathAllocations` asserts zero allocations for `With(...).Inc`, `With(...).Add`, `With(...).Set` and `With(...).Observe`, and the benchmarks report `0 B/op, 0 allocs/op`. Counters are monotonic by contract; `Add` does not reject a negative delta.

## Never exported

No metric name, label name or label value may carry any of the following, and no standard family does:

| Never exported | Reason |
|---|---|
| Job title, company name from a posting, job description or excerpt | Free text from an external source, and personal data about the candidate's search |
| Canonical URL, apply URL, board token, source ID, job ID, external ID | Identifiers of a posting; unbounded cardinality and a link back to the source data |
| User ID, chat ID, Telegram message text, update ID | Personal data and unbounded cardinality |
| Bot token, bearer token, SSM parameter name or value, AWS account ID, credentials | Secrets |
| CV content, preferences, match explanation text | Private data of the candidate |
| Timestamps, error strings, provider response bodies | Unbounded cardinality; errors are counted by `outcome`, not quoted |
| Per-source, per-job, per-user or per-company series | The cardinality rule exists to make these impossible |

The registry cannot judge the meaning of a value. The protection is structural: a closed label vocabulary, a fixed series cap, a length cap, and a caller that passes enumerated constants only. Error strings, URLs and provider payloads must be reduced to an enumerated `outcome` before they reach a handle.

## Scrape endpoint

| Aspect | Behaviour |
|---|---|
| `(*Registry).WriteTo(w io.Writer)` | Implements `io.WriterTo`; runs the collect hook, then writes the whole exposition |
| Ordering | Families sorted by name, series sorted by label values; identical registries produce identical bytes |
| Header lines | `# HELP` then `# TYPE` per family, one sample per line, trailing newline |
| Escaping | In help: `\` and newline. In label values: `\`, `"` and newline |
| Histogram | Cumulative `_bucket` samples, `le="+Inf"` last and equal to `_count`, then `_sum` and `_count` |
| Values | `strconv.FormatFloat(v, 'g', -1, 64)`, so `+Inf`, `-Inf` and `NaN` are written as the format requires |
| `Handler()` | GET only; any other method returns 405 with `Allow: GET` |
| Content type | `text/plain; version=0.0.4; charset=utf-8` |
| Response bound | The exposition is rendered off the request goroutine; exceeding `ScrapeTimeout` (5 s by default) returns 503 and nothing is written from the late render |
| `Collect(func())` | Refreshes gauges just before each scrape, serialized across scrapes, bounded by `CollectTimeout` (2 s by default); on timeout the scrape uses the last known values |

A snapshot is consistent per sample, not across samples: a counter incremented during a scrape may appear in one series and not another. The `+Inf` bucket is always written from `_count` so the two never disagree.

## AWS profile

The zero-cost AWS profile neither exposes nor ships metrics anywhere.

| Question | Answer |
|---|---|
| Is `/metrics` served on AWS? | No. `cmd/lambda` has no HTTP listener; the handler is only reachable in `serve` |
| Are custom CloudWatch metrics emitted? | No. `decisions.md` fixes JSON logs, one summary line per tick, 7-day retention, no custom metrics and no dashboards, even though the free tier includes 10 metrics and 3 dashboards ([CloudWatch pricing](https://aws.amazon.com/cloudwatch/pricing/)) |
| Is anything pushed to a hosted service? | No. No Prometheus server, no remote write, no Amazon Managed Service for Prometheus, no third-party monitoring service, no agent |
| Where do cost alerts come from? | AWS Budgets, whose monitoring and notifications are free of charge ([AWS Budgets pricing](https://aws.amazon.com/aws-cost-management/aws-budgets/pricing/)), not from this package |
| What still bounds consumption on AWS? | The governor and the log summary. The compute ceiling is unchanged: 15 s x 0.25 GB = 3.75 GB-s per tick, 44,640 x 3.75 = 167,400 GB-s per 31-day month against 400,000 GB-s ([Lambda pricing](https://aws.amazon.com/lambda/pricing/)) |

In Compose the endpoint is scraped on loopback. The Helm chart wires metrics in `mode: server` when `config.metrics.enabled` is true; see [Container binding](#container-binding). No public interface is added for metrics and no scraper is deployed. Scraping is optional; the runtime behaves identically when nobody scrapes.

## Runtime wiring

`internal/runtime` owns the registry and the recording points; `cmd/jobradar` owns the socket.
Recording is armed by `Serve` only, so `tick`, `admin`, `estimate`, `mock`, `health`, `version` and
the Lambda entry point expose nothing and record nothing even when `metrics.enabled` is true.

| Setting | Default | Meaning |
|---|---|---|
| `metrics.enabled` | `false` | Build the registry, arm recording in `serve`, open the listener |
| `metrics.listen` | `127.0.0.1:9090` | The only address the scrape listener binds |
| `JOBRADAR_METRICS_ENABLED` | unset | Environment override of `metrics.enabled` |
| `JOBRADAR_METRICS_LISTEN` | unset | Environment override of `metrics.listen` |

The listener is a second `http.Server`, separate from the automation API and from the `/healthz`
and `/readyz` mux. It mounts `/metrics` and nothing else: any other path is 404, any other method
on `/metrics` is 405 with `Allow: GET`, and no token is read.

| Server setting | Value | Reason |
|---|---|---|
| `ReadHeaderTimeout` | 5 s | Bound a slow or hostile header |
| `ReadTimeout` | 10 s | Bound the whole request read |
| `WriteTimeout` | 15 s | Above the 5 s scrape bound, so a slow scrape is answered rather than cut |
| `IdleTimeout` | 60 s | Reap keep-alive connections between scrapes |
| Shutdown grace | 5 s | `serve` stops the metrics listener after the scheduler returns |

### Recording points

| Family | Source | When |
|---|---|---|
| `jobradar_ticks_total{outcome}` | `tick.Report.Outcome` | After each tick in `serve` |
| `jobradar_tick_duration_seconds` | Wall clock around the tick execution | After each tick |
| `jobradar_step_duration_seconds{step}` | `tick.Report.Steps` name and duration | After each tick |
| `jobradar_operating_mode{mode}` | Report mode, refreshed from the governor at scrape | Tick and scrape |
| `jobradar_governor_used{resource,period}` | `UsageReport.Effective` | At scrape |
| `jobradar_governor_claimed{resource,period}` | `UsageReport.Claimed` | At scrape |
| `jobradar_governor_limit{resource,period}` | Configured limit, refreshed from `UsageReport.Limits` | Startup and scrape |
| `jobradar_fetches_total{provider,outcome}` | A runtime wrapper around each provider fetch | Per fetch |
| `jobradar_fetch_bytes_total{provider,direction}` | `FetchStats.BytesIn` and `BytesOut` | Per fetch |
| `jobradar_notifications_total{outcome}` | `notify.Step.Result()` sent and failed | After each tick |
| `jobradar_outbox_depth` | Pages of `OutboxStore.ListDue` | At scrape |
| `jobradar_build_info{version}` | The version stamped into the binary | When `serve` arms recording |

`jobradar_jobs_processed_total`, `jobradar_matches_total`, `jobradar_reservations_total`,
`jobradar_telegram_updates_total` and `jobradar_api_requests_total` are registered at zero and not
recorded yet: their hooks sit in packages this wiring does not change.

### Declared label values

Every series handle is created once at startup, so the tick path only calls `Inc`, `Add`, `Set`
and `Observe` on stored handles. A value outside the declared set is folded to `other`, the
registry's overflow value, and can never create a series.

| Label | Declared values |
|---|---|
| `outcome` on `jobradar_ticks_total` | `completed`, `failed`, `deadline_exceeded`, `skipped_overlap`, `skipped_paused`, `skipped_quota`, `skipped_duplicate`, `other` |
| `step` | `control`, `usage`, `telegram`, `discovery`, `ai`, `notify`, `workshop`, `heartbeat`, `other` |
| `outcome` on `jobradar_fetches_total` | `ok`, `not_modified`, `timeout`, `error`, `other` |
| `outcome` on `jobradar_notifications_total` | `sent`, `failed` |
| `provider` | `greenhouse`, `lever`, `ashby` |
| `direction` | `in`, `out` |
| `resource`, `period` | One pair per configured governor limit, from `governor.limits` |
| `version` | The stamped build version, one series |

A fetch is classified `not_modified` when it returns no error and reports a 304, `timeout` when the
error chain contains `context.DeadlineExceeded`, `error` for any other error and `ok` otherwise.

### Scrape-time collection

`Registry.Collect` refreshes the gauges before the body is written, bounded by the 2 s collect
timeout; on timeout the scrape uses the last known values.

| Gauge | Formula |
|---|---|
| `jobradar_governor_used` | `Effective[resource] = max(local used this period, provider actual + local used in the last 24 h)`; with no provider snapshot the second term is absent, so the gauge equals the local used counter |
| `jobradar_governor_claimed` | `Claimed[resource] = local used + outstanding reservations` |
| `jobradar_governor_limit` | `Limits[resource]`, the configured limit for the resource's period |
| `jobradar_outbox_depth` | Number of pending, unexpired outbox items with `DueAt <= scrape time`, paged 100 at a time over at most 100 pages, so at most 10,000 items are counted |
| `jobradar_operating_mode` | 1 for `UsageReport.Mode`, 0 for the other four modes |

The governor read is the one `admin usage` performs: it can settle expired reservations and move
the mode. With a provider snapshot configured, `used` over-counts on purpose and
`claimed = used + outstanding reservations` no longer holds; without one it does.

### Allocation contract

`TestMetricsHotPathAllocations` asserts `testing.AllocsPerRun` is zero for the tick, fetch and
notification record path, which is the same contract the registry benchmarks establish. The
collect hook runs off the request goroutine and is not on the tick path.

### Container binding

The default listener is loopback and is never public. `configs/jobradar.ai.json` and
`configs/jobradar.ai-test.json` bind `0.0.0.0:9090` inside the container, and Compose publishes
`127.0.0.1:${JOBRADAR_AI_METRICS_PORT:-9090}` only. The automation API keeps its bearer token; the
scrape has none, which is why the two listeners are separate.

The Helm chart sets `metrics.listen` to `0.0.0.0:9090` when metrics are enabled without an address, and
its schema rejects a loopback address, which no Service can reach. It adds a container port, a port on
the ClusterIP Service and a NetworkPolicy ingress rule for pods labelled `jobradar42/access=allowed`.
`mode: cronjob` with metrics enabled fails the render. See the
[Kubernetes runbook](../runbooks/kubernetes.md#metrics).

## Open assumptions

Every row below is an Unverified assumption.

| Assumption | Consequence |
|---|---|
| The Prometheus text exposition format version 0.0.4 is described by the task, not by a URL in `facts.md` | The grammar, escaping rules and content type implemented here follow that description and are pinned by golden tests; no official format page is cited because none is verified |
| Tick buckets 0.25 to 12 s and step buckets 0.01 to 8 s | Proposed boundaries; only the 12 s deadline (15 s - 3 s) is binding. Replace them once tick and step durations are measured |
| Default buckets 0.005 to 10 s for a family registered without a bucket list | Proposed general-purpose boundaries |
| Label value cap of 64 bytes | Proposed; long values collapse into one series instead of being rejected |
| Collect timeout 2 s and scrape timeout 5 s | Proposed; both must stay below the scrape interval of the scraper the operator chooses |
| The enumerated value sets for `outcome`, `result`, `kind`, `operation`, `status_class`, `direction`, `authorisation` | A caller contract, not enforced by the registry; the wiring maps errors and responses to these constants and folds anything else to `other` |
| Metrics listener timeouts of 5 s read header, 10 s read, 15 s write, 60 s idle and a 5 s shutdown grace | Proposed; the write timeout must stay above the scrape timeout and the shutdown grace below the container stop grace period |
| Outbox depth scan of 100 pages of 100 items due at or before the scrape time | Proposed bound; a larger backlog is under-reported, and items scheduled in the future are not counted |
| Default metrics listener `127.0.0.1:9090` | Proposed port; it must not collide with a local Prometheus or another service |
| Folding an undeclared tick outcome or step name to `other` instead of rejecting it | Keeps the series set closed; an unexpected name is visible as `other` rather than as a new series |
| How fresh `GetFreeTierUsage` data is, assumed up to 24 h late; calls are free of charge ([AWS announcement, 2023-11-26](https://aws.amazon.com/about-aws/whats-new/2023/11/aws-free-tier-usage-getfreetierusage-api)) | The governor gauges show local accounting; account-wide usage may lag ([GetFreeTierUsage](https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_freetier_GetFreeTierUsage.html)) |
| Lambda JSON logging with system log level WARN suppressing platform START, END and REPORT lines | The AWS observability story is logs only, and the log volume estimate depends on it ([CloudWatch pricing](https://aws.amazon.com/cloudwatch/pricing/)) |
| Average job-board response size of 150 KB and fetch latency of 400 ms | Used to reason about fetch byte and duration series; measurements must replace them |
| The concurrency limit of a brand-new AWS account | Unchanged by this package; no metric is emitted from Lambda |
