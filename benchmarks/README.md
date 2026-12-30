# Benchmark

A small, repeatable measurement of what Ragmux itself costs: its footprint, the latency it adds
in front of a provider, and the latency of retrieval from its own database. No provider is
called (the upstream is a mock) and no other product is measured.

## Run it

```sh
make bench
make bench BENCH_DURATION=10s   # shorter, for a check of the harness
```

Needs Docker with Compose 2.17 or later and nothing else: the gateway images and the two tools
(stdlib Go) are built inside Docker. The run builds `Dockerfile` and `Dockerfile.aio` from your
working tree, starts a stack that publishes no port, and removes it with its volumes at the end.
The images stay, so that the next run builds faster: `ragmux-bench/app`, `ragmux-bench/aio` and
`ragmux-bench/tools` (which carries the Go toolchain). Remove them with
`docker image rm ragmux-bench/app ragmux-bench/aio ragmux-bench/tools`. A rebuild after a source
change leaves the image it replaces untagged; `docker image prune` removes those, along with
every other untagged image on the machine.
With the default settings the measured part takes about eight minutes, plus the image builds and
the seeding.

Results land in `benchmarks/out/`, which git ignores:

- `results.json` — every figure, with the version, the commit, the hardware and the settings.
- `results.md` — the same figures as tables.

The `Benchmark` workflow (`.github/workflows/benchmark.yml`) runs the same script on a GitHub
runner and uploads both files.

The command fails if any request failed or a scenario completed none; the report is still
written, with the error counts, and must not be quoted.

## What is measured

| Key in `results.json` | Meaning |
|---|---|
| `idle_rss_mb` | Resident set size of the gateway process, freshly started and idle. |
| `idle_memory_mb` | Container memory as `docker stats` reports it: gateway, PostgreSQL, and the all-in-one container on its own. |
| `image_size_mb` | Size of the three images, as `docker image inspect` reports it. |
| `proxy_overhead_ms` | Latency through the gateway minus latency straight to the mock, at p50, p95 and p99. Non-streaming, one request at a time. |
| `retrieve_ms` | p50 and p99 of `POST /v1/retrieve` with hybrid search, one request at a time. |
| `proxy` | Every combination: non-streaming and streaming (time to the first content), concurrency 1, 16 and 64, with both sides and the difference. |
| `retrieve` | Retrieval at concurrency 1 and 16. |

All `_mb` values are MiB (1024 × 1024 bytes).

## Method

- **Stack.** The split layout for the load scenarios: the gateway-only image and
  `pgvector/pgvector:pg17`, pinned to the digest the all-in-one image builds on. Gateway and
  PostgreSQL run with their default settings (`DB_MAX_CONNS=10`, `LOG_LEVEL=info`, request
  logging on). The only extra setting is the allowlist entry that lets the gateway reach the
  mock on a private address.
- **Mock upstream** (`cmd/mockupstream`). A chat completion starts after a fixed 50 ms and is 32
  words long; a stream sends them without further delay. Embeddings are hashed from the text and
  answer at once, so a retrieval figure is the gateway and the database, not an embedding
  provider.
- **Load** (`cmd/bench`). A closed loop: each worker sends the next request when the previous one
  has finished. Each scenario runs a warm-up that is thrown away, then the measured window.
  Percentiles are nearest-rank.
- **Projects.** The proxy scenarios use a project without a RAG store, so no retrieval is part of
  them. No rate limit or budget is set.
- **Corpus.** 500 generated documents with Zipf-distributed pseudo-words, uploaded through the
  admin API and ingested by the gateway; queries are six words each. It is identical on every
  run.

## Reading the figures

- `proxy_overhead_ms` is a difference of percentiles from two separate runs, not a percentile of
  per-request differences. Treat fractions of a millisecond, and the tail on a busy machine, as
  noise; a value can even come out below zero.
- The added latency includes one extra network hop, as a proxy does in production.
- The load generator, the mock, the gateway and PostgreSQL share one machine. At concurrency 64
  they compete for CPU, so compare figures only between runs on the same hardware.
- The gateway keeps up to 20 idle connections per upstream host, so the concurrency 64 figures
  include opening new connections to the mock.
- The retrieval corpus is small (a few thousand chunks) and synthetic. It shows the cost of the
  query path, not search quality, and not how latency grows with a large store.
- Image sizes depend on the engine's storage driver (recorded as `storage_driver`): the
  containerd image store and `overlay2` do not count the same bytes.
- On Docker Desktop everything runs in a virtual machine; the CPU and memory in the report are
  what the engine was given.

## Settings

Environment variables, all optional.

| Variable | Default | |
|---|---|---|
| `BENCH_DURATION` | `30s` | Measured time per scenario. |
| `BENCH_WARMUP` | `3s` | Discarded time before each scenario. |
| `BENCH_CONCURRENCY` | `1,16,64` | Proxy concurrency levels; must include 1. |
| `BENCH_RETRIEVE_CONCURRENCY` | `1,16` | Retrieval concurrency levels; must include 1. |
| `BENCH_DOCS` | `500` | Documents in the store, at most 1000. |
| `BENCH_UPSTREAM_DELAY` | `50ms` | Delay of the mock's chat completions. |
| `BENCH_IDLE_SECONDS` | `15` | Settling time before idle memory is read. |
| `BENCH_KEEP` | | `1` leaves the stack running for inspection. |

A stack kept with `BENCH_KEEP=1` (also after a failed run) is removed with:

```sh
docker compose -p ragmux-bench down --volumes --remove-orphans
```

Its passwords are generated per run and not printed. No port is published either, so inspect it
with `docker logs` and `docker exec` (containers `ragmux-bench-ragmux-1` and
`ragmux-bench-postgres-1`; `psql -U ragmux` works inside the latter).

A published figure should use the defaults, or say what was changed; the report records the
settings either way.
