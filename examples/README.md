# Integration examples

Each directory runs Ragmux and one client with pinned versions. Ragmux is published on
`http://localhost:8765` only (loopback), so run one example at a time.

| Directory | Client | Client address |
|---|---|---|
| [`open-webui/`](open-webui/README.md) | Open WebUI | <http://localhost:3000> |
| [`librechat/`](librechat/README.md) | LibreChat, with MongoDB | <http://localhost:3080> |
| [`n8n/`](n8n/README.md) | n8n, OpenAI Chat Model node | <http://localhost:5678> |
| [`vercel-ai-sdk/`](vercel-ai-sdk/README.md) | a Node script with the Vercel AI SDK | terminal |
| [`claude-code/`](claude-code/README.md) | Claude Code and its MCP client | terminal |

You need Docker with Compose 2.17 or later, and `bash`, `curl`, `jq` and `openssl` on the
host.

## Steps

```bash
cd examples/<name>
cp .env.example .env          # fill in the required values
docker compose up -d --wait ragmux
../bootstrap.sh >> .env       # appends RAGMUX_API_KEY=sk-proj-...
```

Then start and set up the client as the example's README says. The order matters: the
clients read the key when they start.

Remove everything, data included, with `docker compose down --volumes`.

## bootstrap.sh

[`bootstrap.sh`](bootstrap.sh) does the [Usage](../README.md#usage) steps through the
management API: it logs in, creates a model connection and a project, and prints the
project's key, which the gateway shows only once. It reads the environment first and `.env`
in the current directory second; it reads the file, it does not execute it.

| Variable | Default | Purpose |
|---|---|---|
| `RAGMUX_URL` | `http://localhost:8765` | where the gateway answers |
| `ADMIN_USER`, `ADMIN_PASSWORD` | `admin`, required | the administrator the gateway created at its first start |
| `PROJECT_NAME` | `example` | name of the project; also prefixes the connection and store names |
| `PROVIDER_TYPE` | `openai` | a [provider type](../docs/providers.md) |
| `PROVIDER_API_KEY` | empty | the provider's key; it is stored encrypted in Ragmux |
| `PROVIDER_BASE_URL` | empty | required for `custom_openai` and `azure_openai`, and for `ollama` here: its default, `http://localhost:11434`, is the gateway container itself |
| `MODEL_NAME` | required | the chat model |
| `EMBEDDING_MODEL_NAME` | empty | when set, the project also gets a RAG store |
| `EMBEDDING_PROVIDER_TYPE`, `EMBEDDING_BASE_URL` | the chat values, if the provider type is the same | the embedding connection |
| `EMBEDDING_API_KEY` | the chat key, if the provider type and the base URL are the same | the key of the embedding connection |

A second run with the same `PROJECT_NAME` stops without changing anything. Two-factor login
is not supported.

A model server on your own machine, such as Ollama, needs
`PRIVATE_UPSTREAM_ALLOWLIST=host.docker.internal` and a `PROVIDER_BASE_URL` on that host; see
[Private upstreams](../docs/configuration.md#private-upstreams).

## For coding agents

[`skills/ragmux/SKILL.md`](../skills/ragmux/SKILL.md) is a short setup guide for a coding
agent: installation, client settings, MCP and common errors. Copy it into your own
repository, for Claude Code as `.claude/skills/ragmux/SKILL.md`.

## Without a provider key

From a clone of the repository, [`compose.mock.yml`](compose.mock.yml) adds the mock
upstream of the benchmark, which answers every chat request with `word0 ... word31`:

```bash
cd examples/<name>
cp .env.example .env
export COMPOSE_FILE=compose.yml:../compose.mock.yml
```

Set in `.env`, besides the secrets:

```
PROVIDER_TYPE=custom_openai
PROVIDER_BASE_URL=http://mockupstream:9100/v1
MODEL_NAME=mock-chat
```

Then run `docker compose up -d --build --wait ragmux mockupstream` instead of the
`up` command above.

## What is checked

The [`examples` workflow](../.github/workflows/examples.yml) starts each example against the
mock upstream and sends a chat request through the client or its network. It does not click
through any user interface and calls no real provider. Each README says what the workflow
checks and what is not verified.
