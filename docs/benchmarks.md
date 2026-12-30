# Benchmarks

What Ragmux itself costs, from one measured run: memory and image size, the latency it adds in
front of a provider, and the latency of retrieval from its own database.

The figures were taken on 2026-12-30 on Ragmux 0.8.2. The upstream is a mock, so no model
provider is called, and no other product is measured.

## The run

| Item | Value |
|---|---|
| Date | 2026-12-30T06:21:53Z |
| Ragmux | 0.8.2, build `v0.8.2-2-ga09adf7`, commit [`a09adf7`](https://github.com/Ragmux/ragmux/commit/a09adf7ccb7bea4f3e04324a0dfe8baad904b211). The commits after the `v0.8.2` tag change no gateway code. That commit is on the branch of [#63](https://github.com/Ragmux/ragmux/pull/63), which landed on `main` as [`4e8dc31`](https://github.com/Ragmux/ragmux/commit/4e8dc31803edcfee8640db5a2cc9de71c0b28d3e). |
| Runner | GitHub-hosted `ubuntu-latest`: Intel(R) Xeon(R) 6975P-C (x86_64), 4 CPUs and 15.3 GiB available to the container engine |
| Engine | Docker 29.4.2 on Ubuntu 26.04.1 LTS, storage driver `overlayfs` |
| Load | 30 s per scenario after 3 s of warm-up |
| Mock upstream | a chat completion starts after 50 ms |
| Retrieval store | 500 documents, 2500 chunks, 768 dimensions, hybrid search |
| Source | [workflow run 52693688570](https://github.com/Ragmux/ragmux/actions/runs/52693688570) |

## In short

- The idle gateway process has a resident set size of 20.0 MiB.
- With one non-streaming request at a time, the gateway adds 3.85 ms at p50, 4.51 ms at p95 and
  5.30 ms at p99.
- With 64 concurrent requests on this machine, the added p50 is 17.62 ms without streaming and
  41.94 ms to the first content of a stream.
- One hybrid retrieval at a time takes 27.67 ms at p50 and 41.78 ms at p99, not counting the
  time a real embedding provider would need.

## Footprint

Idle means freshly started, with no traffic other than the container health checks, read after
15 s. Memory under load was not measured.

| Component | Idle memory (MiB) | Image size, compressed (MiB) |
|---|---:|---:|
| Gateway process (RSS) | 20.0 | - |
| Gateway container | 7.5 | 6.9 |
| PostgreSQL container | 37.4 | 164.5 |
| All-in-one container | 54.9 | 170.7 |

- The gateway and PostgreSQL rows are the split layout, one container each. The all-in-one
  container was started and measured on its own.
- The two gateway memory figures are different measures. The resident set size includes the
  mapped pages of the executable; the container figure is what `docker stats` reports, which
  leaves out inactive file cache. That is why the container figure can be the smaller one.
- Image sizes are compressed sizes, roughly what a pull downloads. The images take more space
  once unpacked.

## Proxy overhead

Each scenario runs twice: straight to the mock upstream and through the gateway. Latencies are
in milliseconds. For streams, the latency is the time to the first content, not to the end of
the stream. The "Added" columns are the gateway percentile minus the direct percentile.

| Mode | Concurrency | Direct p50 / p95 / p99 | Gateway p50 / p95 / p99 | Added p50 | Added p95 | Added p99 | Gateway req/s |
|---|---:|---:|---:|---:|---:|---:|---:|
| non stream | 1 | 51.30 / 51.53 / 51.86 | 55.15 / 56.04 / 57.16 | 3.85 | 4.51 | 5.30 | 18 |
| non stream | 16 | 51.80 / 52.45 / 53.11 | 56.34 / 60.52 / 64.14 | 4.55 | 8.07 | 11.03 | 281 |
| non stream | 64 | 51.69 / 53.37 / 55.14 | 69.31 / 91.45 / 100.91 | 17.62 | 38.08 | 45.76 | 900 |
| stream ttfb | 1 | 51.19 / 51.48 / 51.69 | 53.57 / 54.31 / 55.49 | 2.38 | 2.83 | 3.80 | 18 |
| stream ttfb | 16 | 51.67 / 53.21 / 54.24 | 56.56 / 63.99 / 67.96 | 4.89 | 10.78 | 13.72 | 252 |
| stream ttfb | 64 | 52.11 / 56.44 / 60.44 | 94.05 / 121.49 / 135.35 | 41.94 | 65.05 | 74.91 | 540 |

The project used here has no RAG store, so no retrieval is part of these requests, and no rate
limit or budget is set. Gateway and PostgreSQL run with their default settings, request logging
included. No request failed.

## Hybrid retrieval

`POST /v1/retrieve` against the store described above. The mock answers the embedding request
at once, so these figures are the gateway and PostgreSQL. In a real deployment, add the round
trip to your embedding provider.

| Concurrency | p50 (ms) | p95 (ms) | p99 (ms) | req/s | Requests | Errors |
|---:|---:|---:|---:|---:|---:|---:|
| 1 | 27.67 | 37.09 | 41.78 | 35 | 1048 | 0 |
| 16 | 181.91 | 255.19 | 288.68 | 87 | 2609 | 0 |

## Reading the figures

- This is a single run on a shared cloud virtual machine. There is no repeat and no variance
  estimate, so do not read much into small differences.
- The load generator, the mock, the gateway and PostgreSQL share the same 4 CPUs. At
  concurrency 64 they compete for them. Compare figures only between runs on the same hardware.
- Retrieval at concurrency 16 is a loaded case too, not the cost of a single query. A search
  holds a database connection for the length of its transaction, and the default pool
  (`DB_MAX_CONNS=10`) is smaller than the 16 workers, so requests can wait for a connection as
  well as share the CPUs. The run did not measure how much each of the two contributes.
- The gateway keeps a limited number of idle connections per upstream host, so the concurrency
  64 figures include opening new connections to the mock.
- The load is a closed loop: each worker waits for its answer before sending the next request.
  The request rates follow from that and are not a maximum throughput.
- An added latency is a difference of percentiles from two separate runs, not a percentile of
  per-request differences. It includes one extra network hop, as a proxy does in production.
- All traffic is plain HTTP on one Docker network, and the mock answers far more predictably
  than a real provider.
- The retrieval corpus is small and synthetic. It shows the cost of the query path, not search
  quality, and not how latency grows with a large store.

## Reproduce it

You need Docker with Compose 2.17 or later.

```sh
git clone https://github.com/Ragmux/ragmux.git
cd ragmux
make bench
```

`make bench` measures the code you have checked out, builds its own throwaway stack and removes
it afterwards. It writes `benchmarks/out/results.json` and `benchmarks/out/results.md`. The
[benchmark README](../benchmarks/README.md) describes the method and the settings, and the
[`Benchmark` workflow](../.github/workflows/benchmark.yml) runs the same script on a GitHub
runner. Your numbers will differ with your hardware and engine.
