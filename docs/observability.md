# Observability

Ragmux exports Prometheus metrics at `/metrics` and OpenTelemetry spans over OTLP/HTTP.
Both are off by default, both are implemented in the standard library
(`internal/metrics/`, `internal/tracing/`), and both are deliberately small: the gateway
takes no Go module dependency for either.

- [Metrics](#metrics)
  - [Turning it on](#turning-it-on)
  - [Why the endpoint is authenticated](#why-the-endpoint-is-authenticated)
  - [Scrape configuration](#scrape-configuration)
  - [The metric set](#the-metric-set)
  - [Cardinality checklist](#cardinality-checklist)
- [`/readyz` and `/healthz`](#readyz-and-healthz)
- [Tracing](#tracing)
  - [Turning tracing on](#turning-tracing-on)
  - [The spans](#the-spans)
  - [Sampling](#sampling)
  - [The trust gate](#the-trust-gate)
  - [No span carries content](#no-span-carries-content)
  - [What a hand-rolled exporter does not get](#what-a-hand-rolled-exporter-does-not-get)
  - [Running a Collector](#running-a-collector)

## Metrics

### Turning it on

| Variable | Default | Meaning |
|---|---|---|
| `METRICS_ENABLED` | `false` | Serve `/metrics` at all. Off, the route does not exist and returns `404`. `true` or `false` only — any other value stops the start-up instead of quietly meaning off. |
| `METRICS_TOKEN` / `METRICS_TOKEN_FILE` | *(none)* | Bearer token every scrape must present. Required unless `METRICS_LISTEN` binds a loopback address. |
| `METRICS_LISTEN` | *(none)* | `host:port`. When set, `/metrics` moves to a second HTTP server and leaves the main router entirely. |
| `METRICS_MAX_SERIES` | `5000` | Ceiling on label combinations; beyond it new ones are dropped and counted. |

```bash
METRICS_ENABLED=true
METRICS_TOKEN=$(openssl rand -hex 24)
```

or, on a host where Prometheus runs alongside the container:

```bash
METRICS_ENABLED=true
METRICS_LISTEN=127.0.0.1:9090
```

`METRICS_ENABLED=true` with neither a token nor a loopback `METRICS_LISTEN` stops the
start with

```
config: METRICS_ENABLED without METRICS_TOKEN would publish per-project usage and spend
unauthenticated; set METRICS_TOKEN or bind METRICS_LISTEN to a loopback address
```

### Why the endpoint is authenticated

The metric set names **every project and every model** in the installation and reports
**per-project token counts and spend**. That is the same data
`/admin/api/projects/{id}/metrics` serves, and that endpoint requires a session. An
unauthenticated `/metrics` would be the one place the product gives it away for free:
anyone who can reach the port learns what your customers are called, which models they
use, how much they send and what it costs you.

So the endpoint is authenticated, and there are exactly two ways to satisfy that:

- **A bearer token.** `Authorization: Bearer <METRICS_TOKEN>`, compared in constant time
  so a wrong token cannot be recovered a byte at a time. Responses carry
  `Cache-Control: no-store`.
- **A loopback bind.** With `METRICS_LISTEN=127.0.0.1:9090` the endpoint is only
  reachable from the machine itself, and a token adds nothing.

`METRICS_LISTEN` does more than move the port. While it is set, `/metrics` is **never
registered on the main router**, so a reverse proxy configured to forward everything, a
path-prefix mistake, or a future route that shadows a `deny` rule cannot expose it.
There is no route to reach.

The endpoint is also excluded from the JSON request log, the way the dashboard's static
assets are: a fifteen-second scrape interval would otherwise be four log lines a minute
about nothing, and the scrape is already counted in the metrics it fetches.

### Scrape configuration

```yaml
# prometheus.yml
scrape_configs:
  - job_name: ragmux
    scrape_interval: 15s
    metrics_path: /metrics
    static_configs:
      - targets: ["ragmux:8765"]
    authorization:
      type: Bearer
      credentials_file: /etc/prometheus/ragmux-metrics-token
```

With `METRICS_LISTEN=127.0.0.1:9090`, point the target at `127.0.0.1:9090` and drop the
`authorization` block.

### Alert rules

[`deploy/prometheus/alerts.yaml`](../deploy/prometheus/alerts.yaml) is a ready set of
Prometheus rules built on the metrics below: scrape target down, `/readyz` failing, a high
`5xx` rate, a high upstream error rate, a stuck ingestion backlog, metric series being
dropped at `METRICS_MAX_SERIES`, a project close to its token budget, and the retention
job lagging. Load it next to the scrape configuration:

```yaml
# prometheus.yml
rule_files:
  - /etc/prometheus/ragmux-alerts.yaml
```

The rules assume the job is named `ragmux`, as in the scrape configuration above; change
the `job` matcher of `RagmuxDown` if yours differs. The thresholds are starting points —
tune them to your traffic before paging anyone on them. The file can be checked with
`promtool check rules deploy/prometheus/alerts.yaml`.

### The metric set

Every name is prefixed `ragmux_`. Durations are seconds, as Prometheus expects.

**HTTP.** Recorded by a middleware installed straight after the request-id middleware, so
it measures everything below it — including a request that panics.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `ragmux_http_requests_total` | counter | `route`, `method`, `status` | Requests by chi route pattern. |
| `ragmux_http_request_duration_seconds` | histogram | `route`, `method` | Buckets `.005 .01 .025 .05 .1 .25 .5 1 2.5 5 10 30 60` — a chat completion legitimately takes 30 s, and a histogram that stopped at 10 would put every real completion in `+Inf`. |
| `ragmux_http_requests_in_flight` | gauge | — | Requests currently being served. |
| `ragmux_http_response_bytes_total` | counter | `route` | Response body bytes written. |

**Gateway.** Recorded at the single deferred chokepoint of a finished chat completion,
which the success, error, mid-stream-failure and client-disconnect paths all reach.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `ragmux_gateway_requests_total` | counter | `project`, `model`, `status`, `streamed` | Chat completions. |
| `ragmux_gateway_request_duration_seconds` | histogram | `project`, `model`, `streamed` | End to end through the gateway handler. |
| `ragmux_gateway_upstream_duration_seconds` | histogram | `provider`, `model` | Time inside the provider call. For a stream it covers the whole stream. |
| `ragmux_gateway_time_to_first_token_seconds` | histogram | `provider`, `model` | Buckets `.05 .1 .25 .5 1 2 5 10 30`. Streams only. |
| `ragmux_gateway_stream_chunks_total` | counter | `provider` | Chunks relayed to clients. |
| `ragmux_gateway_streams_active` | gauge | — | Streams in flight. |
| `ragmux_gateway_tokens_total` | counter | `project`, `model`, `kind` | `kind` is `prompt` or `completion`. |
| `ragmux_gateway_tokens_estimated_total` | counter | `project`, `model` | Requests whose token counts are Ragmux's estimate because the provider reported none. |
| `ragmux_gateway_cost_usd_total` | counter (float) | `project`, `model` | Estimated spend, from the same price table the request log uses. |
| `ragmux_gateway_errors_total` | counter | `project`, `provider`, `type` | `type` is the provider error type, a bounded set. |
| `ragmux_gateway_client_disconnects_total` | counter | — | Completions the client abandoned (status 499). |
| `ragmux_upstream_retries_total` | counter | `reason` | Retries of the same target. `reason` is `dial`, `rate_limited`, `unavailable`, `server_error`, `timeout` or `target_config` and nothing else. |
| `ragmux_upstream_fallbacks_total` | counter | `reason` | Moves to a route's next target, with the same closed `reason` set as the retries. |
| `ragmux_upstream_breaker_state` | gauge | `connection` | Circuit breaker of a model connection on this replica: `0` closed, `1` open, `2` half-open. `connection` is the connection's configured name; it grows with the installation, not with traffic, and each name takes a slot under `METRICS_MAX_SERIES`. A connection appears once this replica has called it and disappears after an hour without traffic; with `BREAKER_FAILURE_THRESHOLD=0` no series is exported. |
| `ragmux_requests_unpriced_total` | counter | `provider` | Successful completions whose model has no entry in the price table, so their spend is missing from `cost_usd_total` and the request log. `provider` is the provider type, a fixed set. |

`tokens_estimated_total` is a separate metric rather than a `estimated="true"` label on
`tokens_total` on purpose: a token series that silently mixes estimated and reported
counts is a trap for anyone doing cost maths. Divide the estimated request count by
`ragmux_gateway_requests_total` to see how much of a model's spend figure is guesswork.

**Limits.**

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `ragmux_limits_denied_total` | counter | `project`, `reason` | `reason` is `rate_limit_rpm`, `rate_limit_tpm`, `budget_daily`, `budget_monthly` or `session_token_cap` (a [session](users-and-limits.md#sessions) over its token cap; the session id itself is never a label). |
| `ragmux_budget_used_ratio` | gauge | `project` | Tokens used over the token budget, for projects that have one: the larger of the daily and the monthly ratio, so `1` means the project is about to be refused. Read from the database at most every 30 s; the same on every replica. Projects without a budget have no series. New projects count against `METRICS_MAX_SERIES` like any other series. A project can also be told by webhook when this crosses 0.8 and 1 (see [Limit alerts](users-and-limits.md#limit-alerts)); the money budget has no gauge. |

The denied request itself is still counted by `ragmux_http_requests_total` with
`status="429"`. A per-minute token denial can come from two checks: the one before
retrieval, and, for a project with a RAG store, a second one once the retrieved context is
known (see [Context and limits](rag.md#context-and-limits)). Both count here as
`rate_limit_tpm`, but only the second also reaches `ragmux_gateway_requests_total` (as a
`429`), because by then the request is routed and has a row to write.

**Retrieval.**

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `ragmux_rag_retrieval_duration_seconds` | histogram | `store`, `backend`, `mode` | Query embedding plus the database search. Buckets `.005 .01 .025 .05 .1 .25 .5 1 2.5 5`. |
| `ragmux_rag_embed_duration_seconds` | histogram | `provider` | The query embedding call alone. |
| `ragmux_rag_rerank_duration_seconds` | histogram | `backend` | Reranking, timed even when the reranker was skipped. |
| `ragmux_rag_rerank_failures_total` | counter | `backend`, `reason` | `reason` is one of `timeout`, `upstream`, `parse`, `unavailable` and nothing else. |
| `ragmux_rag_searches_total` | counter | `store`, `used` | `used` is the backend that **actually answered**. |
| `ragmux_rag_hits_total` | counter | `store` | Passages returned. |
| `ragmux_search_backend_available` | gauge | `backend` | `1` when this server can answer with that backend. |
| `ragmux_rag_skipped_total` | counter | `project`, `reason` | Chat requests of a project with a RAG store that did not retrieve. `reason` is `policy_off`, `client_off`, `tool_turn`, `greeting`, `ack` or `guardrail` (a `pre_retrieval` [guardrail](api.md#guardrails) refused the query) and nothing else; the same value is in the `x-ragmux-rag-skip` header and the request log (see [Retrieval policy](rag.md#retrieval-policy)). |
| `ragmux_guardrail_events_total` | counter | `project`, `stage`, `action` | What the project's [guardrails](api.md#guardrails) did: `stage` is `pre_request`, `pre_retrieval` or `post_response`, `action` is `block`, `redact` or `flag`. `block` counts requests (or answers) refused, `redact` and `flag` count matches. Never the rule id, the text or the position of a match (PRD rule 10) |
| `ragmux_guardrail_webhook_total` | counter | `project`, `outcome` | Calls to the project's guardrail webhook: `outcome` is `ok`, `error`, `timeout` or `skipped_fail_open` (the call failed and `fail_open` let the request through). A failure under `fail_closed` is counted as `error` or `timeout` and answered `503` |
| `ragmux_gateway_key_denied_total` | counter | `reason` | Requests refused with `403` because the key's [network allowlist](users-and-limits.md#network-allowlists) did not admit them: `reason` is `ip_not_allowed` or `origin_not_allowed`. The key, the address and the origin are not labels; the key's id is in the `warn` log line |
| `ragmux_webhook_deliveries_total` | counter | `purpose`, `outcome` | Outbound webhook attempts: `purpose` is `guardrail` or `alerts`, `outcome` is `delivered`, `retry` (an attempt failed and was rescheduled), `failed` (out of attempts, or a guardrail call that failed) or `disabled` (the receiver answered `410 Gone` and its endpoint was closed). Never the URL or the receiver's reply. For `alerts` this is the delivery of [limit alerts](users-and-limits.md#limit-alerts); a rising `retry` or `failed` says the receiver is down, and costs the requests nothing |
| `ragmux_rag_query_condense_total` | counter | `outcome` | Condense calls of projects with `query_strategy: condense`, by outcome: `ok`, `error`, `timeout` or `invalid`. Everything but `ok` means that request retrieved with the last user message instead; a rising share of the others says the condense model is slow or unreliable (see [Query strategy](rag.md#query-strategy)). No call is made, and nothing is counted, for a first question. |
| `ragmux_rag_index_missing` | gauge | — | RAG stores whose vectors have no usable HNSW index: a width above 4000 dimensions, or 2001 to 4000 whose table has no valid halfvec index yet. They are searched with an exact scan, which is correct but slows down with size; reindex the second kind from the dashboard or with `POST /admin/api/rag-stores/{id}/reindex` (see [Embedding width](rag.md#embedding-width)). Counted at startup, recounted when such a store is deleted or re-bound and when an index build finishes. A positive value is a reason to act, not an outage. |

`used` differs from the store's configured `search_backend` when the configured one is
not available on this server and the search fell back to pgvector. Comparing the two is
how a silent fallback becomes visible:

```promql
sum by (store) (rate(ragmux_rag_searches_total{used="pgvector"}[5m]))
  and on() ragmux_search_backend_available{backend="pg_search"} == 0
```

**Ingestion.**

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `ragmux_ingest_jobs_total` | counter | `outcome` | `ready`, `failed`, `cancelled` or `lease_lost`. |
| `ragmux_ingest_duration_seconds` | histogram | — | One document's parse, chunk, embed and store cycle. Buckets `1 5 15 30 60 120 300 600 900`. |
| `ragmux_ingest_chunks_total` | counter | — | Chunks written. |
| `ragmux_ingest_embed_tokens_total` | counter | `source` | Embedding tokens spent by ingestion: `reported` (the provider's count) or `estimated` (characters divided by 4, when it reports none). |
| `ragmux_ingest_claims_total` | counter | `outcome` | `claimed`, `empty` or `error`. |
| `ragmux_ingest_lease_lost_total` | counter | — | Jobs another replica took over. |
| `ragmux_documents` | gauge | `status` | Documents by status; `pending` is the cluster's ingestion backlog. |

`ragmux_documents` is a `SELECT status, count(*) FROM documents GROUP BY status` with its
own three-second timeout, **cached for 30 seconds**. Backlog depth is a database property
now that the queue lives there, and without the cache a scrape storm — several Prometheus
replicas, or a dashboard refreshing — would become a query storm against the same table
ingestion is writing to. A scrape that cannot reach the database serves the previous
values rather than zero: an alert would read a zero as "the backlog drained".

**Database pool.** All read from `pgxpool.Stat()`, which costs no query.

| Metric | Type | Meaning |
|---|---|---|
| `ragmux_db_pool_total_conns` | gauge | Connections the pool holds. |
| `ragmux_db_pool_idle_conns` | gauge | Idle connections. |
| `ragmux_db_pool_acquired_conns` | gauge | Connections checked out. |
| `ragmux_db_pool_max_conns` | gauge | `DB_MAX_CONNS`. |
| `ragmux_db_pool_acquires_total` | gauge | Successful acquires since start. |
| `ragmux_db_pool_empty_acquires_total` | gauge | Acquires that waited for a free connection; a rising rate means `DB_MAX_CONNS` is the bottleneck. |

**Self.**

| Metric | Type | Meaning |
|---|---|---|
| `ragmux_build_info` | gauge | Always `1`; `version` and `go_version` in the labels. |
| `ragmux_process_start_time_seconds` | gauge | Process start, Unix seconds. |
| `ragmux_go_goroutines`, `ragmux_go_memstats_heap_inuse_bytes`, `ragmux_go_memstats_alloc_bytes_total`, `ragmux_go_gc_cycles_total` | gauge | Read through `runtime/metrics`, which does not stop the world. |
| `ragmux_metrics_series_dropped_total` | counter | Label combinations refused at `METRICS_MAX_SERIES`. Drops are also logged at `error`, at most once a minute. Alert on `increase(...[1h]) > 0`: any value above zero means metrics are being lost. |
| `ragmux_tracing_spans_dropped_total` | counter | Spans discarded because the export queue was full. |
| `ragmux_tracing_export_failures_total` | counter | Export attempts abandoned after their one retry. |
| `ragmux_retention_last_success_timestamp_seconds` | gauge | Unix time of the last retention pass this replica completed without error; `0` until it has run one. Only the replica holding the leader lock runs the pass, so read it with `max()` across replicas. |

### Cardinality checklist

The metric set is designed so that the number of series grows with the **size of the
installation** — projects, models, RAG stores, routes — and never with traffic. Every
label added to this repository has to pass this list:

- [ ] **Route labels come from the chi pattern**, read *after* `next.ServeHTTP` returned
      (chi fills it during routing), never from `r.URL.Path`. That single decision is the
      primary guard: `/admin/api/rag-stores/{id}/documents` is one series, the path would
      be one per document id. A request no route matched is labelled `unmatched`, so a
      404 sweep for `/wp-admin/...` collapses into one series. Dashboard static assets
      collapse into `/admin/*`.
- [ ] **Model labels come from the model connection** (`conn.ModelName`), resolved
      server-side. Never the model string the client sent: it is attacker-controlled and
      an unbounded label value is a memory bug, not a cosmetic one.
- [ ] **Project and store labels are numeric ids.** Not names — a name can be renamed,
      which orphans a series, and a name is user-supplied text.
- [ ] **Failure reasons are constants from a closed set.** `rerank_failures_total` takes
      `timeout|upstream|parse|unavailable`, never `err.Error()`, which quotes upstream
      bodies and model replies. `limits_denied_total` takes the `limits.Reason*`
      constants.
- [ ] **Values the client or the upstream chooses are mapped onto a closed set plus
      `other`.** Two labels look bounded and are not, so both go through an explicit
      allowlist in `internal/obs`:
    - `method` is whatever token the client wrote on the request line. `GET POST PUT
      PATCH DELETE HEAD OPTIONS` pass through; every other verb — `PROPFIND`, a
      lowercase `get`, a per-request UUID — becomes `other`.
    - `errors_total{type}` is `provider.Error.Type`, which `upstreamError` copies out of
      the upstream response body. The upstream therefore picks the value, and an
      upstream that returns an id per response would mint a series per response. Known
      types (Ragmux's own `upstream_error`, `invalid_request_error`, `timeout`, plus the
      documented OpenAI and Anthropic vocabularies) pass through; anything else becomes
      `other`. The error is still counted — only the label is collapsed.
- [ ] **Never** a label taken from a header, an error message, a filename, a query
      string, a user agent or an IP address.

The same rule binds span attributes, which leave the process for a third-party
collector: `http.request.method` on `http.server` goes through the same mapping.

`ragmux.request_id` is generated, never read from the request. Ragmux installs its own
`obs.RequestID` in place of chi's `middleware.RequestID`, because chi's starts from the
client's `X-Request-Id` header and only generates an id when it is absent — which would
put attacker-chosen bytes on a span.

Validating the header instead does not make that safe, which is worth stating plainly: a
charset-and-length filter cannot tell a generated id from a credential, because they are
the same shape. A Ragmux gateway key is `sk-user-` plus 43 characters from an unreserved
alphabet — 51 bytes that pass any such filter — and so are an AWS `AKIA…` key, an OpenAI
`sk-` key and every hex or base64url token short enough to fit a length cap. For spans
and metrics the header is therefore not read at all, which makes the guarantee structural
rather than a question of how good the filter is.

`/v1` is the one deliberate exception, and it is kept away from telemetry. A client may
send its own `X-Request-Id` to a `/v1` endpoint (1 to 128 characters of `A-Z a-z 0-9 . _ : -`;
anything else is replaced, never rejected). That value goes to exactly three places that
stay inside your own boundary: the `X-Request-Id` response header that echoes it back, the
`request_logs.request_id` column, and a `client_req_id` log field. `req_id` in the same
log lines stays the generated id, so the gateway's lines and the `http` access line of one
request join on `req_id`; the access line also carries `client_req_id`, which is how a
client's id finds it. The client's value is kept in the gateway's own context key; the
`ragmux.request_id` span attribute and every metric label still come from the generated
id. A client that puts a credential in the header can
therefore expose it to itself and to whoever reads your database or your logs, not to the
collector. `/admin/api` is unchanged: its `X-Request-Id` is generated.

If a proxy in front of Ragmux generates `X-Request-Id` and you correlate on it, that
correlation ends at this hop — Ragmux answers with an id of its own. Configure the proxy
to emit `traceparent` as well and set `TRACING_TRUST_INCOMING=true`, and the two sides
share a trace id in your tracing backend. Read [the trust gate](#the-trust-gate) first,
because that setting also lets a client choose the trace id and the sampled flag.

Be clear about what that does and does not recover. It joins **traces**. It does not join
**logs**: Ragmux log lines carry `req_id`, which is the generated request id (and
`client_req_id` when the client sent its own), and no log line carries a trace id, so a proxy log line and a Ragmux log line still have no shared
field to match on. And the proxies that typically mint `X-Request-Id` — nginx's
`$request_id`, HAProxy's `unique-id` — do not emit `traceparent` unless you configure it,
which usually means an OpenTelemetry module rather than a log-format change.

The registry enforces a backstop regardless: at `METRICS_MAX_SERIES` new combinations are
refused, counted in `ragmux_metrics_series_dropped_total` and logged at **`error`** (at
most once a minute, so a hot loop of refusals cannot become the log itself).

**Treat a non-zero drop counter as an incident, not a note.** The cap has no eviction: once
it is full, every *new* legitimate series is refused from then on — a project created
today, a model added today, that project's `ragmux_gateway_cost_usd_total` series. Existing
series keep updating, so nothing looks broken; the new ones simply never appear. Hitting
the cap almost always means a label went unbounded, so look for the cause first and raise
`METRICS_MAX_SERIES` only once you know the cardinality is legitimate.

Eviction was considered and rejected. Dropping the least recently used series would keep
legitimate metrics from freezing, but it costs a write on every observation — a lock or an
atomic store on the scrape path — and an evicted counter that comes back starts at zero,
which Prometheus reads as a counter reset and turns into a silently wrong `rate()`. Data
that is visibly missing is preferred to data that is quietly wrong.

## The request log

A `/v1` call that gets past authentication and request validation writes one row to
`request_logs`, whatever happened to it afterwards: a rate-limit or budget denial is a row
with its `429`, an upstream failure a row with its error. A call answered earlier writes
no row: a `401` or `403`, a `400` for a malformed body or a missing `messages`,
`project_required`, and a route or provider that could not be resolved. Those responses
still carry an `X-Request-Id`, but looking it up in `request_logs` finds nothing. One request is one
row — a retry or a fallback changes `attempt`, it does not add rows. Besides the usage and
cost columns, a row identifies the request:

| Column | Meaning |
|---|---|
| `request_id` | The `X-Request-Id` the response carried: the client's, when it sent a valid one, otherwise generated. Indexed, so `WHERE request_id = '…'` is a lookup. Rows written before it existed have `NULL` |
| `endpoint` | Which `/v1` endpoint served it: `chat.completions`, `messages`, `embeddings`, `retrieve`, `rerank` or `moderations` |
| `requested_model` | The `model` string the client sent — cut to 256 bytes when longer, NUL bytes removed; empty when it sent none. `model_name` is still the connection's real model. This is client-chosen text: it lives in the table and the dashboard, never in a metric label |
| `route` | The name of the route that picked the connection. `NULL` for the implicit route and for projects without routes. Like `requested_model`, it lives in the table only, never in a metric label |
| `attempt` | How many upstream calls the request took in total, retries and fallbacks included; `1` for a call that went upstream once, `NULL` for a denial that never reached the upstream |
| `fallback_from` | The `connection_id` of the first target, whenever the request moved past it to another target (also when no target answered; the row then records the last failure). `NULL` otherwise |
| `session_id` | The `X-Ragmux-Session` the request carried (1 to 128 characters of `A-Z a-z 0-9 . _ : -`), `NULL` when it carried none. Client-chosen text, so it lives in the table and the admin API only, never in a metric label or a span attribute. Indexed `(project_id, session_id, created_at)` for the session detail view |
| `tool_names` | The tools the model *called* in its answer: sorted, without duplicates, at most 32 names of at most 64 bytes; `NULL` when it called none. Names only — no arguments, no results. The tools offered in the request are not recorded |
| `tools_denied` | How many tools the project's [tool lists](users-and-limits.md#tool-governance) removed from the request; `0` when none. The names go to the gateway log at `warn` level |
| `end_user` | The [end user](api.md#end-users-and-tags) the request was made for: `X-Ragmux-End-User`, else the body's own field (`safety_identifier`, `user`, `metadata.user_id`); 1 to 128 characters of `A-Z a-z 0-9 . _ : @ + = / -`. `NULL` when the request named none. Client-chosen text, so it lives in the table, the CSV export and the admin API only, never in a metric label, a span attribute or a log field. Indexed `(project_id, end_user, created_at)` for the rows that have one (migration `0034`) |
| `tags` | The request's tags (`X-Ragmux-Tags` or `ragmux.tags`): at most 8 of at most 64 bytes, sorted, without duplicates; `NULL` when it had none. Same rules as `end_user`; not indexed. Both columns are added by migration `0033` |
| `rag_skip_reason` | Why a request of a project with a RAG store did not retrieve: `policy_off`, `client_off`, `tool_turn`, `greeting`, `ack` or `guardrail`; `NULL` when it retrieved, when the project has no store and on rows from before migration `0022`. Like the metric label, a closed set — never text a client wrote. It is in the table only: the admin API's request log and the CSV export do not carry it |
| `guardrail_blocked_stage` | The stage at which a [guardrail](api.md#guardrails) `block` rule (or the webhook) refused something: `pre_request`, `pre_retrieval` (the retrieval was skipped or refused) or `post_response`; `NULL` otherwise |
| `guardrail_redactions`, `guardrail_flags` | How many matches were replaced and how many were only flagged, over all stages; `0` when none. Counts, never the matches |
| `guardrail_rules` | The ids of the rules that matched (and `webhook:<reason>` for the webhook), without duplicates, at most 16; `NULL` when none. Rule ids are the operator's own text, so they live in the table only, never in a metric label |
| `guardrail_webhook` | `ok`, `error`, `timeout` or `skipped_fail_open` for a request that consulted the guardrail webhook; `NULL` otherwise. These guardrail columns are added by migration `0032`; the admin API's request log and the CSV export do not carry them |

`rag_used` and `rag_hits` say whether retrieved context reached the model and how many passages it held; a request whose context was refused by the second per-minute token check (see [Context and limits](rag.md#context-and-limits)) is a `429` with `rag_used = false`. The condense and rerank calls of a request add their tokens to its row.

`session_id`, `tool_names` and `tools_denied` are added by migration `0029` (the session index by `0030`, built `CONCURRENTLY` like the request id index); the rows of sessions are summarised in `session_usage`, which retention trims with the request logs.

[`POST /v1/feedback`](api.md#post-v1feedback) scores are kept in `request_feedback` (migration `0040`), one row per `(project_id, request_id)`: `score` (`1` or `-1`), an optional `label`, the sending key's `api_key_id` (`NULL` once the key is deleted) and `created_at` / `updated_at`. There is no content and no free text in it. Retention deletes the rows with the request logs (`LOG_RETENTION_DAYS`, by `created_at`). Feedback has no Prometheus metric in this release; read it through `GET /projects/{id}/feedback/summary` in the admin API.

`request_id` is a column, never a metric label (see the
[cardinality checklist](#cardinality-checklist)). The identifying columns are added by
migrations `0016` and `0017` (`rag_skip_reason` by `0022`); the index is built `CONCURRENTLY`, so upgrading does not lock a large
`request_logs` table against writes. Replicas that start together
take turns on that build (a session advisory lock, polled rather than waited on), and an
interrupted build repairs itself: PostgreSQL leaves an `INVALID` index behind, the next
start drops it and builds it again, and the migration is only recorded once the index is
valid. If the build fails, startup fails with the error instead of recording a broken
index.

## `/readyz` and `/healthz`

Two probes with two different jobs. Neither needs authentication and neither reports
anything about projects or usage.

| | `/healthz` | `/readyz` |
|---|---|---|
| Question | Is this process alive? | Should this replica receive traffic? |
| Checks | The pool answers a ping | The pool answers **and** `MAX(version)` in `schema_migrations` has reached the head migration this binary embeds |
| Used by | The container `HEALTHCHECK`, `ragmux -healthcheck` | A load balancer or Kubernetes readiness probe |
| Unchanged in 0.4 | yes | new |

`/healthz` is deliberately untouched, so every existing probe and the image's
`HEALTHCHECK` keep their meaning.

In the bodies below **`N` stands for a migration number, not a literal**: `migrations` is
whatever `MAX(version)` in `schema_migrations` is and `expected_migrations` is the head
the running binary embeds. Only the relation between the two decides the answer, and both
numbers move with every release, so they are written symbolically here rather than pinned
to whatever the repository happened to be at.

`/readyz` answers `200`:

```json
{"status":"ok","version":"<x.y.z>","migrations":N,"expected_migrations":N}
```

and `503` with `"status":"migrating"` while the applied version is **behind** the binary's:
the tables this build expects do not exist yet, so the replica cannot serve.

**A schema ahead of the binary is not a readiness failure.** The comparison is deliberately
one-directional. In a `maxSurge` rolling upgrade the first new pod migrates the shared
database; from that moment every old replica — all of them still carrying traffic — sees a
schema newer than its own. Failing readiness there would take the entire fleet out of
rotation in the middle of a deploy that is supposed to be seamless, and a rollback to the
previous image could never become ready at all. Ragmux migrations are additive and
non-narrowing (`ADD COLUMN IF NOT EXISTS`, new tables, no drops), so the older code keeps
working against the newer schema. It answers `200` and says so:

```json
{
  "status": "ok",
  "version": "<x.y.z>",
  "migrations": N+1,
  "expected_migrations": N,
  "degraded": ["the database schema is at migration N+1, ahead of the N this binary embeds; this replica is running older code against a newer schema"]
}
```

Because `/readyz` returns `200`, nothing alerts on this by itself — that is the operator's
to wire up. It is expected during a deploy and unexpected afterwards, so alert on the
`degraded` entry persisting rather than on its appearance. **This rests on migrations
staying additive and non-narrowing**; dropping a column, narrowing a type, or adding a
constraint or unique index to an existing column would break the old replicas this
decision keeps in rotation, and has to be staged instead — see
[`/readyz` during a rolling upgrade](scaling.md#readyz-during-a-rolling-upgrade) for the
full list and the expand/contract recipe.

**A degraded search backend is not a readiness failure either.** A RAG store configured for
`pg_search` on a server without the extension keeps answering — the search falls back to
pgvector — so taking the replica out of rotation would turn a degraded-but-working
condition into an outage. It is reported instead as an informational field alongside the
`200`:

```json
{
  "status": "ok",
  "version": "<x.y.z>",
  "migrations": N,
  "expected_migrations": N,
  "degraded": ["pg_search is not installed on this server; 2 rag store(s) configured for it fall back to pgvector"]
}
```

Alert on the `degraded` field or on `ragmux_search_backend_available`; do not gate
traffic on either.

## Tracing

### Turning tracing on

| Variable | Default | Meaning |
|---|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | *(none)* | Collector base URL, e.g. `http://otel-collector:4318`. `/v1/traces` is appended unless already present. |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | *(none)* | Traces-signal URL; wins over the base URL. |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/json` | Transport: `http/json` (the default), `grpc`, or `http/protobuf` (accepted, sent as `http/json`). See [Exporting over gRPC](#exporting-over-grpc). |
| `OTEL_EXPORTER_OTLP_TRACES_PROTOCOL` | *(none)* | Traces-signal transport; wins over `OTEL_EXPORTER_OTLP_PROTOCOL`. |
| `OTEL_EXPORTER_OTLP_INSECURE` | `false` | gRPC only: a bare `host:port` endpoint is plaintext instead of TLS. `OTEL_EXPORTER_OTLP_TRACES_INSECURE` wins over it. See [Exporting over gRPC](#exporting-over-grpc). |
| `TRACING_ENABLED` | *(endpoint set)* | `true` when an endpoint is configured, `false` otherwise. An explicit `false` always wins. |
| `TRACING_TRUST_INCOMING` | `false` | Continue a trace the client started. |
| `OTEL_EXPORTER_OTLP_HEADERS` | *(none)* | `k=v,k2=v2` sent with every export. |
| `OTEL_SERVICE_NAME` | `ragmux` | `service.name`. |
| `OTEL_RESOURCE_ATTRIBUTES` | *(none)* | Extra resource attributes, same form. |
| `OTEL_TRACES_SAMPLER_ARG` | `0.05` | Head sampling probability, `0` to `1`. |

Configuring an endpoint is what turns tracing on; there is no separate switch to
remember. `TRACING_ENABLED=false` is the override for an environment where a sidecar
injects the `OTEL_*` variables and you want this one process quiet.

While tracing is off, a span site costs one atomic load and one branch, and allocates
nothing.

### The spans

There are nine span sites and no more. They are hand-written, so each one is a
decision rather than a by-product.

| Span | Kind | Where | Attributes |
|---|---|---|---|
| `http.server` | Server | middleware after the request-id middleware | `http.request.method`, `http.route` (the chi pattern, read after the handler ran), `http.response.status_code`, `ragmux.request_id` |
| `chat {model}` / `embeddings {model}` / `rerank {model}` / `retrieval {store id}` | Internal | the `/v1/chat/completions`, `/v1/embeddings`, `/v1/rerank` and `/v1/retrieve` handlers; see [Request span names](#request-span-names) | `ragmux.project.id`, `gen_ai.operation.name`, `gen_ai.provider.name`, `gen_ai.request.model`, `gen_ai.response.model`, `gen_ai.response.finish_reasons`, `ragmux.stream`, `gen_ai.usage.input_tokens`, `gen_ai.usage.output_tokens`, `gen_ai.usage.cache_read.input_tokens` (the ones the endpoint has), `ragmux.route`, `ragmux.attempts`, `ragmux.fallback.from_connection`, `gen_ai.data_source.id` (retrieval) |
| `gateway.attempt` | Internal | one upstream call of the retry and fallback walk; a child of the request span | `ragmux.attempt`, `ragmux.retry`, `ragmux.fallback`, `ragmux.fallback.from_connection`, `ragmux.connection.id`, `ragmux.route`, `gen_ai.operation.name`, `gen_ai.provider.name`, `gen_ai.request.model`, `error.type` |
| `rag.retrieve` | Internal | `Retriever.SearchWith` | `ragmux.rag.store_id`, `.mode`, `.backend`, `.top_k`, `.hits` |
| `rag.condense` | Client | around the query condense call; only a request that attempts a condense opens one | `gen_ai.provider.name`, `ragmux.condense.outcome` |
| `rag.embed_query` | Client | around the query embedding call | `gen_ai.provider.name`, `gen_ai.system` (deprecated) |
| `rag.rerank` | Client | around the rerank call | `ragmux.rerank.backend`, `ragmux.rerank.fallback` |
| `provider.chat` / `provider.embed` / `provider.rerank` | Client | `internal/provider/http.go`, `doRequest` / `doStream` | `server.address` (host only), `gen_ai.provider.name`, `gen_ai.system` (deprecated), `gen_ai.operation.name` (`chat` or `embeddings`; absent on rerank), `http.response.status_code`, `ragmux.stream.bytes` |
| `ingest.document` | Internal | the ingestion worker; its own trace root | `ragmux.document.id`, `.store_id`, `.chunks`, `.attempt` |

#### Request span names

The request span follows the GenAI convention, `{operation} {model}`, and takes its name
once the request has been routed, because that is when the model is known:

| Endpoint | Span name | Why |
|---|---|---|
| `POST /v1/chat/completions` | `chat {model}` | The convention's own name. `{model}` is the model name of the connection that answered. |
| `POST /v1/embeddings` | `embeddings {model}` | Same. |
| `POST /v1/rerank` | `rerank {model}` | The convention registers no rerank operation, so `rerank` is a custom value of `gen_ai.operation.name`. It keeps the `{operation} {model}` shape so rerank traces sort next to the others. |
| `POST /v1/retrieve` | `retrieval {store id}` | `retrieval` is a registered operation, and the convention names it after its data source, not a model. The only model in a search is the store's embedding model, which says little about the call; the store is what you filter on. The id is also in `gen_ai.data_source.id`. |

A request refused before a model was chosen (a bad key, a malformed body, an unknown
route) keeps the fixed names `gateway.chat_completion`, `gateway.embeddings`,
`gateway.retrieve` and `gateway.rerank`. There is no model to put in the name yet.

On a route with fallback targets the name carries the model that **finally answered**,
or the last target tried when none did; the individual targets are the `gateway.attempt`
spans beneath it.

#### Attempts

Every upstream call of the walk (see [Retry and fallback](providers.md#retry-and-fallback)) is its own
`gateway.attempt` child span, whether it is a retry of the same target or the first call
to a fallback target. Provider spans (`provider.chat`, `rag.embed_query`, ...) hang
beneath the attempt that made them, so a trace reads top to bottom as request, attempt,
upstream call.

| Attribute | Meaning |
|---|---|
| `ragmux.attempt` | The attempt's number within the request, from `1`. Retries and fallbacks share one count. Absent on a `target_config` failure: that target's adapter could not be built, no call left the gateway, so it is not an attempt (it is not in `ragmux.attempts` or the request log's `attempt` either). |
| `ragmux.retry` | How many times this same target had already been tried; `0` on its first call. |
| `ragmux.fallback` | `true` when the target is not the route's first. |
| `ragmux.fallback.from_connection` | On a fallback attempt, the id of the route's first target. |
| `ragmux.connection.id` | The connection this attempt called. |
| `ragmux.route` | The route name, when the request went through one. |
| `error.type` | On a failed attempt, the failure class (a closed set: `dial`, `rate_limited`, `unavailable`, `server_error`, `timeout`, `target_config`, or `terminal`), never the upstream's own error text. |

The request span repeats the outcome: `ragmux.attempts` is the number of attempts made
(when more than zero), `ragmux.route` the route, and `ragmux.fallback.from_connection`
the first target when a fallback served the request.

The `gen_ai.*` names follow the OpenTelemetry GenAI semantic conventions:

- **`gen_ai.provider.name` replaces `gen_ai.system`.** Both are emitted in 0.4.2 so a
  dashboard can move over; `gen_ai.system` is removed in a later release. The value is the
  provider type with two names mapped to the convention's own: `gemini` becomes
  `gcp.gemini` and `cohere_rerank` becomes `cohere`. Every other type passes through
  unchanged.
- **`gen_ai.response.model` is the model the upstream says answered**, which can be a
  dated snapshot of the one requested. Adapters that echo the requested model back fall
  back to the connection's model name. The value is cut at 128 bytes.
- **`gen_ai.response.finish_reasons` is a closed set**: `stop`, `length`, `tool_calls`,
  `content_filter`, `function_call`, and `other` for anything else the upstream sends.
  A stream reports every distinct reason it saw.

Two details worth knowing:

- **A streaming `provider.chat` span ends when the response body closes**, not when the
  headers arrive, so it covers the whole stream. A span that stopped at the header phase
  would report a forty-second completion as a two-hundred-millisecond call — precisely
  the number you opened the trace to find.
- **`ingest.document` is a trace root with no inbound parent.** A document reprocessed
  from the dashboard would otherwise hang a job that may run for minutes off the HTTP
  request that only queued it, and that request's span closes in milliseconds.

`internal/provider/http.go` is also the single place `traceparent` (and `tracestate`) is
written outbound, since every chat, embed, stream and rerank call funnels through
`doRequest`. Propagation is one code path rather than one per adapter.

### Sampling

Head-based, at `OTEL_TRACES_SAMPLER_ARG` (default `0.05`). The decision is made once when
a trace starts and inherited by every span beneath it, so a sampled request is complete
or absent, never half there. One request in twenty is enough to see the latency structure
of the gateway without paying to store every chat completion.

An unsampled trace still propagates its context downstream, so a service you call can
sample its own side into the same trace id.

### The trust gate

`TRACING_TRUST_INCOMING` is `false` by default, which means an inbound `traceparent`
header is **ignored** and every request starts a new trace here.

That is a deliberate refusal of a convenience. The gateway is reachable by anyone holding
an API key, and a client that can set `traceparent` can pin every request it makes into a
single trace id and set the sampled flag on all of it. That is a cheap way to flood the
collector from outside and to make one trace unreadable. Turn the gate on only when the
callers are your own services behind your own boundary — which is exactly the case where
a continued trace is worth something.

The `tracestate` header is forwarded verbatim but bounded at 512 bytes: it goes out to
every upstream, and an unbounded client-supplied value does not belong there.

### No span carries content

**One rule: no attribute value ever carries message content, the retrieval query, passage
text, a filename, the system prompt, or a credential.** A span is exported to a
third-party collector; it is metadata, not payload.

Three consequences that are easy to get wrong and are handled in the code:

- An upstream failure is recorded on a span by its **bounded error type**, not its
  message. A provider that quotes the offending request back inside a `400` would
  otherwise export prompt text to the collector. The full message still reaches the
  client and the request log, which stay inside your own boundary.
- A failed `ingest.document` is recorded by a reason, not its error message:
  `unsupported_file_type`, `text_too_large`, `parse_failed`, `chunk_failed`,
  `embed_failed`, `store_failed`, `timeout`, `cancelled`, `ingestion lease lost` or
  `ingest_failed`. The full message is on the document, in the dashboard and the API, and
  in the log.
- `rag.retrieve` says which store was searched, how, and how many passages came back. It
  never says what was searched for.

`internal/e2e` enforces this with a test that pushes five distinct markers through the
stack — message content, passage text, a filename, the system prompt and a provider
credential — flushes the exporter into a stand-in collector, and greps the captured OTLP
payload for each of them. The same test asserts that the eight span names it lists did arrive (`rag.condense` is not among them), so
it cannot pass by exporting nothing.

### What a hand-rolled exporter does not get

`internal/tracing` is about three hundred lines of standard library. That buys a
dependency-free binary and costs the following, all of which you would get from the
OpenTelemetry Go SDK:

- **No auto-instrumentation.** Only the spans above exist. pgx queries, chi
  routing, DNS resolution and TLS handshakes produce no spans at all, so a slow query
  shows up as unexplained time inside its parent span rather than as a span of its own.
  This is the largest single difference and the one to remember when reading a trace.
- **No metrics or logs signal.** OTLP carries three signals; this exports one. Metrics go
  to Prometheus at `/metrics`, logs to stdout as JSON.
- **OTLP/gRPC is minimal.** It is opt-in, see [Exporting over gRPC](#exporting-over-grpc),
  and does one thing: unary `Export` calls, uncompressed, with no service config and no
  load balancing.
- **No compression.** Payloads are uncompressed (JSON over HTTP, protobuf over gRPC). At a 5 % sample rate on a gateway
  this is small; at 100 % on a busy one it is not.
- **No span links, events or baggage.** Attributes and a status, nothing else.
- **No resource auto-detection.** Nothing is inferred about the host, container,
  Kubernetes pod or cloud region. Set what you need in `OTEL_RESOURCE_ATTRIBUTES`, or let
  the Collector's `resourcedetection` processor add it.
- **No tail sampling, no retry queue.** One retry after a second, then the batch is
  dropped and counted in `ragmux_tracing_export_failures_total`. A backlog of retries
  would compete with the requests that produced it.

By default the exporter speaks **OTLP/HTTP with the JSON encoding**, which is what an
OpenTelemetry Collector accepts on port 4318 with no extra configuration. Vendor-direct endpoints vary
and several are protobuf-only, so pointing Ragmux straight at a vendor may or may not
work depending on the vendor. **The supported configuration is to point Ragmux at a
Collector** and let the Collector talk to your backend — which is also where you add
compression, retries, tail sampling and resource detection, all of the things in the list
above.

### Exporting over gRPC

Some Collectors and vendor agents only open the gRPC receiver (port 4317). Set the
protocol to switch the exporter to OTLP/gRPC:

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4317
OTEL_EXPORTER_OTLP_PROTOCOL=grpc
```

- HTTP stays the default. `http/protobuf` is accepted so a sidecar that injects it does
  not break start-up, but the body is still the JSON encoding.
- **The scheme picks the security of the connection.** `http://host:4317` is plaintext
  HTTP/2; `https://host:4317` and a bare `host:4317` are TLS. A plaintext link is
  something you opt into by writing `http://`. The OpenTelemetry way to the same end,
  `OTEL_EXPORTER_OTLP_INSECURE=true` (or `OTEL_EXPORTER_OTLP_TRACES_INSECURE`, which wins),
  makes a bare `host:4317` plaintext; an explicit `http://` or `https://` always decides for
  itself, and the HTTP transport ignores the variable.
- A path in the endpoint (`/v1/traces`) is ignored: a gRPC target names a server.
- `OTEL_EXPORTER_OTLP_HEADERS` are sent as gRPC metadata. Batching, the one retry and
  `ragmux_tracing_export_failures_total` behave as over HTTP, and a collector that
  answers with a non-zero `grpc-status` counts as a failed export.
- An endpoint that cannot be parsed, or an unknown protocol, is a start-up error.

The span contents are identical on both transports. The gRPC client is built on the
standard library's HTTP/2 rather than `google.golang.org/grpc`, so the binary gains no
dependency.

### Running a Collector

`docker-compose.otel.yml` and `otel-collector.yaml` in the repository root are a
copy-paste starting point:

```bash
docker compose -f docker-compose.yml -f docker-compose.otel.yml up -d
```

The overlay adds an `otel-collector` service on the gateway's network and sets
`OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4318` on the `ragmux` service. Out of
the box the Collector logs the spans it receives, which is enough to confirm the wiring;
`otel-collector.yaml` has commented exporters for Jaeger, Tempo and an OTLP vendor
endpoint to replace the debug one with.

The Collector address is operator-configured, like `DATABASE_URL`, so the outbound SSRF
guard that governs provider calls does not apply to it: `http://otel-collector:4318` is a
private address on purpose and does not need `ALLOW_PRIVATE_UPSTREAMS`.
