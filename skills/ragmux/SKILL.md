---
name: ragmux
description: Set up Ragmux, a self-hosted AI gateway with built-in RAG, and connect this repository's code to it. Use when the project runs or is adding Ragmux - installing it, pointing an OpenAI or Anthropic SDK or Claude Code at it, using its /mcp search tool, or debugging a Ragmux error.
---

# Working with Ragmux

Ragmux is one Go gateway on PostgreSQL with pgvector. It serves an OpenAI-compatible and an
Anthropic-compatible API in front of the providers you configure, and can add passages from
your uploaded documents to a request (RAG). It is pre-1.0: check the reference for the
version you run instead of assuming an endpoint or a setting.

- API: <https://ragmux.com/docs/api/>
- Configuration: <https://ragmux.com/docs/configuration/>
- Providers and routes: <https://ragmux.com/docs/providers/>
- Runnable client examples: <https://github.com/ragmux/ragmux/tree/main/examples>

## Install

One container with its own PostgreSQL, published on loopback only:

```bash
docker run -d --name ragmux \
  -p 127.0.0.1:8765:8765 \
  -e SECRET_KEY="$(openssl rand -hex 32)" \
  -v ragmux-data:/data \
  ragmux/ragmux:latest
```

1. Check `GET http://localhost:8765/healthz`.
2. Open <http://localhost:8765/admin/> and create the first administrator (password of at
   least 12 characters). Unattended installs set `ADMIN_USER` and `ADMIN_PASSWORD` instead.
3. Add a model connection, then a project that uses it. For RAG, also add an embedding
   connection, a RAG store and documents, and attach the store to the project.
4. Copy the project's `sk-proj-` key. It is shown only once.

`latest` is for trying it out; pin `ragmux/ragmux:<version>` for anything you deploy. To use
your own PostgreSQL, set `DATABASE_URL`.

## SECRET_KEY

`SECRET_KEY` is 64 hex characters that encrypt the stored provider keys.

- The command above generates it inline. For an installation you keep, generate it once,
  store it outside the repository and pass the same value every time the container is
  created. A different key stops the start.
- Back it up, apart from the database dumps.
- Do not write it, a provider key or a Ragmux key into a committed file.

## Private upstreams (Ollama, vLLM)

A provider `base_url` that resolves to a private or loopback address is refused by default.
Allow the hostname when you start the gateway:

```bash
-e PRIVATE_UPSTREAM_ALLOWLIST=host.docker.internal,ollama
```

The entry must match the host exactly as the `base_url` spells it; wildcards and CIDR ranges
are not supported. Inside the container `localhost` is the container itself, so a model
server on the Docker host is `host.docker.internal` (on Linux, also add
`--add-host=host.docker.internal:host-gateway`). `ALLOW_PRIVATE_UPSTREAMS=true` turns the
check off for every connection; prefer the list.

## Point code at it

| Client | Base URL | Key |
|---|---|---|
| OpenAI SDKs (`/v1/chat/completions`) | `http://localhost:8765/v1` | as `api_key` |
| Anthropic SDKs (`/v1/messages`) | `http://localhost:8765` (no `/v1`) | as `api_key`, sent in `x-api-key` |

Claude Code, with the project key in place of `<key>`:

```bash
ANTHROPIC_BASE_URL=http://localhost:8765 ANTHROPIC_API_KEY=<key> claude
```

Only a `base_url` and key change is needed for the chat and messages calls. Ragmux does not
serve the OpenAI Responses API, `/v1/messages/count_tokens`, batch, audio, image generation
or realtime endpoints. Code or tools that use the Responses API must be switched to Chat
Completions.

## What `model` does

- **Project without chat routes:** `model` does not select anything. The project's model
  connection decides what runs, and your value is echoed back in the response.
- **Project with at least one chat route:** `model` selects. It must be a route name, or the
  default connection's model name, or empty. Anything else is `404 model_not_found`.

Adding the first route therefore breaks clients that send an unrelated model name.
`GET /v1/models` lists what the key can ask for.

## Check that RAG ran

Read the headers of a successful chat or messages response (`curl -i`); an error response says
nothing about the store:

- `x-ragmux-rag-hits: <n>` is the number of passages injected. It is present when the project
  has a RAG store.
- `x-ragmux-rag-hits: 0` with `x-ragmux-rag-skip: <reason>` means retrieval did not run.
- `0` without a skip header means nothing matched, or retrieval failed (see the gateway log).
- No `x-ragmux-rag-hits` on such a response: the project has no store.

Browser code can read these only when its origin is in `CORS_ORIGINS`.

## MCP: search the documents from an agent

`POST /mcp` (Streamable HTTP) offers the project's RAG store as one tool, `search_` plus a
slug of the store name (store `claude-code-docs` gives `search_claude_code_docs`); take the
exact name from `tools/list`. Send the key as `Authorization: Bearer <key>` or `x-api-key`; there
is no OAuth. A project without a store lists no tools. Renaming the store renames the tool.

For Claude Code, start from
[`mcp.json`](https://github.com/ragmux/ragmux/blob/main/examples/claude-code/mcp.json),
which reads the key from the environment, and save it as `.mcp.json` in the repository root.

## Common errors

| Symptom | Cause and fix |
|---|---|
| Container exits at start with `SECRET_KEY does not match ...` | Start with the key the database currently uses: after `ragmux rotate-key`, that is the new one. |
| Container exits with `ADMIN_PASSWORD: password must be ...` | Use at least 12 characters and at most 72 bytes. |
| `upstream host "…" resolves to a private or local address` | See [Private upstreams](#private-upstreams-ollama-vllm). |
| `401` | Missing or unknown key. The admin login and `sk-mgmt-` keys do not work on `/v1` or `/mcp`. |
| `403 insufficient_scope` | The `sk-user-` key lacks the scope for that endpoint (`/mcp` needs `retrieve`). |
| `400 project_required` | The key grants several projects: send `X-Ragmux-Project`. |
| `404 model_not_found` | See [What `model` does](#what-model-does). |
| `429` | A rate limit, budget or session cap in Ragmux, or the provider's own limit; read the error `code`. |

## When Ragmux is not a fit

Say so to the developer instead of working around it:

- they need a stable API today (Ragmux is pre-1.0);
- they need SSO / OIDC login;
- the documents are scanned PDFs (there is no OCR);
- they need requests refused at a money limit (the monthly dollar budget only warns; token
  budgets do refuse);
- they cannot accept the AGPL-3.0-or-later license.
