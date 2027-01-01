# Ragmux

Ragmux is a self-hosted AI gateway: one OpenAI-compatible and Anthropic-compatible API in front of several LLM providers, with built-in retrieval (RAG) from your own documents. One Go binary and one PostgreSQL database with pgvector — no Redis, no separate vector database.

[![Designed & Maintained with Tan](https://muhammetsafak.com/badges/designed-maintained-with-tan.svg)](https://muhammetsafak.com/tan/)

Ragmux sits between your applications and LLM providers. Provider credentials stay on the
server, and a request can be augmented with passages retrieved from documents you upload
(RAG). All state lives in one PostgreSQL database with the
[pgvector](https://github.com/pgvector/pgvector) extension. More at <https://ragmux.com>.

## Who it is for

Ragmux fits when you want to run the gateway yourself, serve OpenAI and Anthropic clients
from one place, and answer from your own documents with PostgreSQL as the only database.

It is **not** the right choice if:

- you need a stable API today: Ragmux is pre-1.0 (see [Project Status](#project-status));
- you need SSO / OIDC login;
- your documents are scanned PDFs: there is no OCR, and a PDF without a text layer is rejected;
- you need a hard spending cap in money: the monthly dollar budget only warns (token budgets
  do refuse requests);
- your organisation cannot accept the AGPL (see [License](#license)).

## Measured footprint

One run on 2026-12-30 with Ragmux 0.8.2, on a GitHub-hosted runner with 4 CPUs and a mock
upstream (no model provider is called):

- **Memory:** the idle gateway process has a resident set size of 20.0 MiB; PostgreSQL is
  not included.
- **Added latency:** 3.85 ms at p50 with one non-streaming request at a time, on a project
  with no RAG store, rate limit or budget.
- **Hybrid retrieval:** 27.67 ms at p50, one query at a time over 500 documents, 2500 chunks,
  not counting the time a real embedding provider would need.

Method, higher concurrency and limits of the figures: [Benchmarks](docs/benchmarks.md).

## Features

- **Providers:** `openai`, `azure_openai`, `anthropic`, `gemini`, `deepseek`, `ollama` and
  `custom_openai` (vLLM, LM Studio, LiteLLM or any OpenAI-compatible server), plus
  `cohere_rerank` and `voyage_rerank`. Presets cover Mistral, xAI and Groq; see
  [Providers](docs/providers.md).
- **OpenAI-compatible API:** `/v1/chat/completions` (JSON and SSE streaming), `/v1/models`,
  `/v1/embeddings`, `/v1/retrieve`, `/v1/rerank`, `/v1/moderations` and `/v1/feedback`. The
  official SDKs work after changing `base_url` and `api_key`; Anthropic and Gemini requests
  are translated, tool calls included.
- **Anthropic-compatible API:** `/v1/messages`. The Anthropic SDKs and Claude Code work after
  changing the base URL. On an Anthropic connection the request and the answer pass through
  as they are, beta headers included; on any other connection the request is translated, so
  one Claude client can be routed to Gemini or an OpenAI-compatible server. See
  [`POST /v1/messages`](docs/api.md#post-v1messages).
- **Reasoning:** one `reasoning_effort` setting is mapped onto each provider's thinking
  controls, thinking blocks travel between turns in `ragmux_thinking`, and `response_format`
  works on Anthropic too; see [Reasoning effort](docs/providers.md#reasoning-effort).
- **Agents:** an MCP server at `/mcp` that exposes the project's RAG store as a search tool,
  per-project tool allow and deny lists, and `X-Ragmux-Session` to follow, and cap, an agent's
  run; see [MCP endpoint](docs/api.md#mcp-endpoint) and
  [Tool governance](docs/users-and-limits.md#tool-governance).
- **Routes, retry and fallback:** named routes with prioritised, weighted targets, retries
  before the first byte and a circuit breaker per connection; see
  [Routing](docs/providers.md#routing).
- **RAG stores:** PDF, DOCX, HTML, TXT and Markdown, section-aware chunking, hybrid search
  (pgvector with Postgres full-text ranking or ParadeDB BM25), reranking, a search language
  per store, document metadata with filtering at query time, no re-embedding of duplicate
  uploads, and HNSW-indexed embeddings of up to 4000 dimensions; see
  [Retrieval](docs/rag.md).
- **RAG behaviour per project:** where the retrieved context goes in the prompt (so a cached
  system prompt stays cacheable), a retrieval policy that skips greetings and tool turns,
  and a query strategy that condenses a conversation into one standalone question. A request
  can narrow retrieval through a `ragmux` object and receive its sources, streamed or not.
- **Projects and API keys:** one `sk-proj-` key per project, mapped to a model connection, a
  system prompt and an optional RAG store; scoped `sk-user-` and `sk-mgmt-` keys with expiry
  and revocation.
- **Access control:** `admin`, `editor` and `viewer` roles, project membership, login
  lockout, optional two-factor login with TOTP and recovery codes, and an audit log of every
  management action; see
  [Two-factor authentication](docs/users-and-limits.md#two-factor-authentication-totp).
- **Guardrails:** per-project rules that block, redact or flag Turkish citizen ids, IBANs,
  regular expressions and word lists before the request, before retrieval and on the answer
  (streams included), an optional signed guardrail webhook, and `/v1/moderations`. Matched
  content is never stored; see [Guardrails](docs/api.md#guardrails).
- **Key hardening:** a CIDR and a browser `Origin` allowlist per gateway key, and allow and
  deny lists for the request fields the gateway passes through unread; see
  [Network allowlists](docs/users-and-limits.md#network-allowlists).
- **Secrets:** provider credentials, webhook secrets and TOTP secrets are encrypted at rest;
  the key can be held in HashiCorp Vault (Transit) or AWS KMS instead of the environment; see
  [Secret key sources](docs/configuration.md#secret-key-sources).
- **Limits and cost:** per-project rate limits and token budgets shared across replicas,
  limits per end user (`X-Ragmux-End-User`), signed webhook alerts at 80 % and 100 % of a
  budget, a monthly dollar budget that only warns, prompt-caching passthrough and an editable
  price table that estimates request cost; see [End users and tags](docs/users-and-limits.md#end-users-and-tags)
  and [Limit alerts](docs/users-and-limits.md#limit-alerts).
- **Feedback and privacy:** a score and a label per request through `/v1/feedback`, without
  content, and KVKK anonymisation of a user or an end user that keeps the usage history; see
  [`POST /v1/feedback`](docs/api.md#post-v1feedback) and
  [Anonymisation (KVKK)](docs/users-and-limits.md#anonymisation-kvkk).
- **Observability and scale:** request logs, an authenticated Prometheus `/metrics`
  endpoint, OpenTelemetry traces, and several replicas against one PostgreSQL; see
  [Observability](docs/observability.md) and [Scaling](docs/scaling.md).

## Quick Start

Requires Docker. One container runs the gateway with its own PostgreSQL 17 and pgvector:

```bash
docker run -d --name ragmux \
  -p 127.0.0.1:8765:8765 \
  -e SECRET_KEY="$(openssl rand -hex 32)" \
  -v ragmux-data:/data \
  ragmux/ragmux:latest
```

Open <http://localhost:8765/admin/>. On a fresh database the dashboard asks you to
**create the first administrator** (username and a password of at least 12 characters);
that form only works while no user exists. For unattended installs pass
`-e ADMIN_USER=admin -e ADMIN_PASSWORD=<ADMIN_PASSWORD>` instead and the account is
created on first start (the password is 12 characters at least, 72 bytes at most; on an
empty database a shorter one stops the start with an error).

- **`SECRET_KEY` encrypts the provider credentials.** Without it the gateway generates
  `/data/ragmux/secret.key` inside the volume, which you then have to back up as well as
  the database. Back the key up, and store it apart from the database dumps.
- **The port is published on loopback only.** Put a TLS-terminating reverse proxy in front
  for network access; see [Deployment](#deployment). Change the mapping to `-p 8765:8765`
  only deliberately.
- **Local models:** provider URLs on private networks (Ollama on the Docker host, a vLLM
  service on the same Docker network) are refused by default as an SSRF guard. Add
  `-e PRIVATE_UPSTREAM_ALLOWLIST=host.docker.internal,ollama` to the command above; see
  [Private upstreams](docs/configuration.md#private-upstreams).

`latest` is for trying it out. Pin a version in production; see [Which image](#which-image).

## Installation

### Which image

Three variants are published from every release:

| Tag | What it is | Choose it when |
|---|---|---|
| `ragmux/ragmux:latest` | **All-in-one:** the gateway plus its own PostgreSQL 17 + pgvector in one container (`Dockerfile.aio`). | You want one container and no database to operate. The default for most installations. |
| `ragmux/ragmux:latest-app` | **Gateway only**, on a distroless base; you point it at your own PostgreSQL with `DATABASE_URL` (`Dockerfile`). | You already run PostgreSQL, or you want **several gateway replicas** against one database. |
| `ragmux/ragmux:latest-paradedb` | **All-in-one on ParadeDB:** its PostgreSQL carries `pg_search` (BM25) as well as `pgvector` (`Dockerfile.aio.paradedb`). | You want the lexical half of hybrid retrieval answered by BM25. |

The `-paradedb` image takes the same command and volume layout as the default one. Docker
Hub is the primary registry; the tag matrix, the GHCR mirror and the platforms are under
[Published images](docs/configuration.md#published-images).

A deployment you care about should name the release it was tested against
(`ragmux/ragmux:<version>`), or the manifest digest that `cosign verify` reports. Images
are signed from v0.3.1 onward; see
[Verifying the container image](SECURITY.md#verifying-the-container-image).

### Docker Compose

Compose works from a clone of the repository and is the better route for your own
PostgreSQL, the split layout, ParadeDB, several replicas or the scheduled backup profile:

```bash
git clone https://github.com/ragmux/ragmux.git
cd ragmux
cp .env.example .env
echo "SECRET_KEY=$(openssl rand -hex 32)" >> .env
docker compose up -d
```

That is the same all-in-one image and `/data` volume as the `docker run` above, with `.env`
as the one place configuration lives. Back the generated `SECRET_KEY` up, and store it apart
from the database dumps.
The other files layer on top:

| File | What it runs |
|---|---|
| [`docker-compose.yml`](docker-compose.yml) | the default all-in-one container, plus a `backup` profile |
| [`docker-compose.split.yml`](docker-compose.split.yml) | the gateway (`-app`) next to its own `pgvector/pgvector:pg17`; needs `SECRET_KEY`, `POSTGRES_PASSWORD` and `RAGMUX_DB_PASSWORD` in `.env` |
| [`docker-compose.paradedb.yml`](docker-compose.paradedb.yml) | the split layout with ParadeDB in place of pgvector, for BM25 lexical retrieval |
| [`docker-compose.scale.yml`](docker-compose.scale.yml) | an overlay on the split file: several gateway replicas behind nginx; see [Scaling](docs/scaling.md) |
| [`docker-compose.otel.yml`](docker-compose.otel.yml) | an overlay adding an OpenTelemetry Collector; see [Observability](docs/observability.md) |

For a PostgreSQL you already operate, set `DATABASE_URL` and the default container skips
its embedded server, or run the `-app` image with `DATABASE_URL` and `SECRET_KEY`. See
[Deployment layouts](docs/configuration.md#deployment-layouts).

### Kubernetes (Helm)

A **beta** Helm chart for the gateway-only image is in
[`deploy/helm/ragmux`](deploy/helm/ragmux); install it from a clone of the repository. You
bring the PostgreSQL and a Secret with `DATABASE_URL` and `SECRET_KEY`, and name that Secret
in the chart's required `existingSecret` value; see
[Kubernetes](docs/scaling.md#kubernetes).

### Examples and agent skill

[`examples/`](examples/) has runnable setups for Open WebUI, LibreChat, n8n, the Vercel AI
SDK and Claude Code with its MCP client. For a coding agent that should set Ragmux up for
you, there is a skill in [`skills/ragmux/SKILL.md`](skills/ragmux/SKILL.md).

## Usage

The steps below use the management API; the dashboard at `/admin/` does the same through
forms. It is a single-page UI embedded in the binary: viewers get read-only screens,
editors the forms, administrators the user and audit screens. Every screen is listed in
[Dashboard](docs/dashboard.md).

**1. Log in** and keep the session token:

```bash
TOKEN=$(curl -s localhost:8765/admin/api/login -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"<ADMIN_PASSWORD>","bearer":true}' | jq -r .token)
AUTH="Authorization: Bearer $TOKEN"
```

**2. Add model connections** (a chat model and, for RAG, an embedding model):

```bash
curl -s localhost:8765/admin/api/models -H "$AUTH" -H 'Content-Type: application/json' -d '{
  "name": "claude", "provider_type": "anthropic", "api_key": "<ANTHROPIC_API_KEY>", "model_name": "claude-sonnet-4-5"}'
curl -s localhost:8765/admin/api/models -H "$AUTH" -H 'Content-Type: application/json' -d '{
  "name": "openai-embed", "provider_type": "openai", "api_key": "<OPENAI_API_KEY>", "model_name": "text-embedding-3-small"}'
```

**3. Create a RAG store and upload documents** (optional):

```bash
curl -s localhost:8765/admin/api/rag-stores -H "$AUTH" -H 'Content-Type: application/json' -d '{
  "name": "handbook", "embedding_connection_id": 2}'
curl -s localhost:8765/admin/api/rag-stores/1/documents -H "$AUTH" -F file=@handbook.pdf
curl -s localhost:8765/admin/api/rag-stores/1/documents -H "$AUTH"    # status: pending → processing → ready
```

**4. Create a project** and get its `sk-proj-` key (shown only once):

```bash
curl -s localhost:8765/admin/api/projects -H "$AUTH" -H 'Content-Type: application/json' -d '{
  "name": "support-bot", "model_connection_id": 1, "rag_store_id": 1,
  "system_prompt": "You are the company support assistant."}'
```

**5. Call it like OpenAI.** The `model` field is echoed back but the project decides the
real model (a project with [routes](docs/providers.md#routing) uses it to pick one).
Retrieved passages are injected into the system prompt (or in front of the last user
message, by project setting) and counted in the `x-ragmux-rag-hits` header.

```bash
curl -N localhost:8765/v1/chat/completions \
  -H "Authorization: Bearer <PROJECT_KEY>" -H 'Content-Type: application/json' \
  -d '{"model":"default","stream":true,"messages":[{"role":"user","content":"How many vacation days do I get?"}]}'
```

```python
from openai import OpenAI
client = OpenAI(base_url="http://localhost:8765/v1", api_key="<PROJECT_KEY>")
resp = client.chat.completions.create(model="default", stream=True,
    messages=[{"role": "user", "content": "How many vacation days do I get?"}])
for chunk in resp:
    # Guard the array: an upstream may send a frame with no choices, and
    # asking for usage adds a final chunk that carries only the token counts.
    if chunk.choices:
        print(chunk.choices[0].delta.content or "", end="")
```

The Anthropic SDKs and Claude Code take the same key in `x-api-key`; point them at the
gateway's base URL, without `/v1`:

```bash
ANTHROPIC_BASE_URL=http://localhost:8765 ANTHROPIC_API_KEY=<PROJECT_KEY> claude
```

```python
from anthropic import Anthropic
client = Anthropic(base_url="http://localhost:8765", api_key="<PROJECT_KEY>")
msg = client.messages.create(model="default", max_tokens=256,
    messages=[{"role": "user", "content": "How many vacation days do I get?"}])
print(msg.content[0].text)
```

Endpoints, roles per endpoint and the error envelope are in the
[API reference](docs/api.md).

## How It Works

```text
client  ──►  POST /v1/chat/completions  or  POST /v1/messages   (<PROJECT_KEY>)
             │
             ├─ project → model connection (provider credentials stay server-side)
             ├─ project → RAG store (optional): embed query → top-k chunks → inject context
             └─ adapter: OpenAI · Anthropic · Gemini · DeepSeek · Ollama · custom OpenAI (vLLM…)
                          JSON and SSE streaming, answered in the schema of the endpoint called
                          (/v1/messages on an Anthropic connection takes the native path)
             │
             └─ PostgreSQL + pgvector: users, connections (AES-256-GCM keys), projects,
                documents (bytea), chunks, HNSW vector indexes, request logs
```

The binary is pure Go and ships as a static executable. Schema changes are embedded SQL
files applied at startup under an advisory lock, so several replicas can start against one
database.

## Configuration

Configuration is environment variables. The ones most installations touch:

| Variable | Default | Purpose |
|---|---|---|
| `DATABASE_URL` | required for `-app` image | PostgreSQL connection string; the all-in-one image uses its embedded server when unset |
| `SECRET_KEY` | `DATA_DIR/secret.key` fallback | 64 hex characters; encrypts provider credentials at rest |
| `PORT` | `8765` | HTTP listen port |
| `ADMIN_USER`, `ADMIN_PASSWORD` | `admin`, none | Create the first administrator on an empty database |
| `TRUST_PROXY_HEADERS` | `false` | Take the client address from `X-Forwarded-For`; enable only behind a reverse proxy |
| `TRUSTED_PROXY_CIDRS` | none | Networks whose proxy headers are honoured |
| `SECURE_COOKIES` | `false` | Mark the session cookie `Secure` unconditionally |
| `ALLOW_PRIVATE_UPSTREAMS` | `false` | Let provider URLs point at private networks |
| `PRIVATE_UPSTREAM_ALLOWLIST` | none | Hostnames allowed to resolve to private addresses |
| `PRIVATE_WEBHOOK_ALLOWLIST` | none | Hostnames an outbound webhook may reach on a private address |
| `SECRET_KEY_SOURCE` | `env` | Where the key comes from: `env`, `vault_transit` or `aws_kms` |

Every variable, default and the `-healthcheck` / `-version` flags are in
[Configuration](docs/configuration.md).

## Deployment

- **State is the `/data` volume plus `SECRET_KEY`.** In the all-in-one image `/data/pg` is
  the PostgreSQL cluster and `/data/ragmux` holds the `secret.key` fallback. With the split
  layout the gateway is stateless and the state is the `pgdata` volume plus `SECRET_KEY`.
- **Terminate TLS in front.** Put a reverse proxy before the gateway and set
  `TRUST_PROXY_HEADERS` and `SECURE_COOKIES`; see
  [Behind a reverse proxy](docs/configuration.md#behind-a-reverse-proxy).
- **Back up.** Use `scripts/backup.sh` (`pg_dump -Fc`, both layouts) or the scheduled
  `backup` Compose profile; see [Backup and restore](docs/backup-restore.md).
- **Scale out** with the `-app` image and an external PostgreSQL; see
  [Scaling](docs/scaling.md).

## Upgrading

Back up first, then pull and restart:

```bash
scripts/backup.sh && docker compose pull && docker compose up -d
```

With `docker run`, `scripts/backup.sh` does not apply; dump the database directly, then pull,
recreate the container on the same volume with the **same** `SECRET_KEY` (a new key cannot
decrypt stored credentials). See [Backup and restore](docs/backup-restore.md).

```bash
docker exec -u postgres ragmux pg_dump -Fc --no-owner --no-privileges -d ragmux > ragmux.dump
```

Before you turn on the guardrails, network allowlists or two-factor login, read
[Rolling back](docs/scaling.md#rolling-back-after-v08-security-features-are-on): an older
binary does not enforce them.

Migrations run at gateway start. The PostgreSQL major version inside the all-in-one image
never changes within a minor series, and pulling a newer image never runs `pg_upgrade`; see
[Deployment layouts](docs/configuration.md#deployment-layouts). Release notes are in
[CHANGELOG.md](CHANGELOG.md).

## Documentation

Reference pages are on <https://ragmux.com> and in this repository.

| Page | Contents |
|---|---|
| [Configuration](docs/configuration.md) | every environment variable and default, flags, subcommands, Compose variables, reverse-proxy notes |
| [API reference](docs/api.md) | authentication, roles per endpoint, the `/v1` surface including `/v1/messages`, `/v1/moderations` and `/v1/feedback`, the MCP endpoint, guardrails, error envelope and error codes, `/healthz` |
| [Retrieval (RAG)](docs/rag.md) | formats, chunking, hybrid search, store language, metadata filters, reranking, context placement, retrieval policy, context format |
| [Users, roles and limits](docs/users-and-limits.md) | roles matrix, login protection, two-factor login, anonymisation, network allowlists, audit log, rate limits, budgets, limit alerts, end users, tool governance, guardrails, sessions, retention |
| [Providers](docs/providers.md) | provider types and presets, translation details, reasoning effort, structured output, model-level capabilities, routing, retry, fallback |
| [Backup and restore](docs/backup-restore.md) | what to back up, scripts, scheduled backups, restore runbook |
| [Scaling](docs/scaling.md) | several replicas, shared state, leased ingestion, rolling restarts, rolling back |
| [Dashboard](docs/dashboard.md) | every screen of the embedded dashboard |
| [Observability](docs/observability.md) | `/metrics`, the metric table, `/readyz` vs `/healthz`, tracing |
| [Benchmarks](docs/benchmarks.md) | measured footprint, added proxy latency and retrieval latency, and how to reproduce them |
| [Changelog](CHANGELOG.md) | release notes |

Also in this repository:

| Path | Contents |
|---|---|
| [`examples/`](examples/) | runnable client integration examples |
| [`skills/ragmux/SKILL.md`](skills/ragmux/SKILL.md) | setup skill for coding agents |
| [`deploy/helm/ragmux`](deploy/helm/ragmux) | Helm chart (beta) for the gateway-only image |

### Comparisons

Written by the Ragmux project, including where the other product fits better.

| Page | Question |
|---|---|
| [Self-hosted AI gateway comparison](https://ragmux.com/learn/self-hosted-ai-gateway-comparison/) | license, database requirements and built-in retrieval side by side |
| [Ragmux vs LiteLLM](https://ragmux.com/learn/ragmux-vs-litellm/) | which self-hosted gateway fits |
| [Ragmux vs Portkey](https://ragmux.com/learn/ragmux-vs-portkey/) | open-source gateway or hosted control plane |
| [Ragmux vs OpenRouter](https://ragmux.com/learn/ragmux-vs-openrouter/) | self-hosted gateway or hosted router |
| [Ragmux vs Cloudflare AI Gateway](https://ragmux.com/learn/ragmux-vs-cloudflare-ai-gateway/) | edge control plane or self-hosted retrieval |
| [Ragmux vs Helicone](https://ragmux.com/learn/ragmux-vs-helicone/) | gateway or observability platform |
| [Ragmux vs Langfuse](https://ragmux.com/learn/ragmux-vs-langfuse/) | retrieval gateway or engineering platform |

## Project Status

**Beta.** Ragmux is pre-1.0: the public API, configuration keys and metric names can still
change between minor versions, and each change is listed in the
[CHANGELOG](CHANGELOG.md). The direction after the current release is in
[ROADMAP.md](ROADMAP.md); OCR for scanned PDFs, SSO / OIDC login, refusing requests over a
budget in money and an import tool for 0.1 databases are not scheduled.

## Contributing

Bug reports, documentation fixes and pull requests are welcome; see
[CONTRIBUTING.md](CONTRIBUTING.md) for the development setup and the pull request process.

## Security

Do not report security vulnerabilities in public issues; see [SECURITY.md](SECURITY.md).

## License

Licensed under the [GNU Affero General Public License v3.0 or later](LICENSE)
(AGPL-3.0-or-later). If you run a modified version as a network service, the AGPL requires
you to offer its users the corresponding source.

The fonts in `web/fonts/` are third-party and licensed under the SIL Open Font License 1.1;
the licence texts sit next to them.
