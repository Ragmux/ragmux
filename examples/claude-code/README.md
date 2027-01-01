# Claude Code

Ragmux `0.8.2`; Claude Code runs on your machine. Start with the
[common steps](../README.md#steps). Set `EMBEDDING_MODEL_NAME` in `.env` before running
`bootstrap.sh` if you want the MCP search tool.

## Environment variables

Claude Code talks to [`POST /v1/messages`](../../docs/api.md#post-v1messages). The base URL
has no `/v1`:

```bash
export RAGMUX_API_KEY="$(sed -n 's/^RAGMUX_API_KEY=//p' .env | tail -n 1)"
ANTHROPIC_BASE_URL=http://localhost:8765 ANTHROPIC_API_KEY="$RAGMUX_API_KEY" claude
```

With `ANTHROPIC_API_KEY` set, Claude Code uses the gateway key instead of your subscription.
On an `anthropic` connection requests pass through unchanged; on any other provider they are
translated.

## MCP

A project with a RAG store offers it as the tool `search_<store>` at
[`/mcp`](../../docs/api.md#mcp-endpoint); here that is `search_claude_code_docs`. Upload
documents to the `claude-code-docs` store in the dashboard
(<http://localhost:8765/admin/>). [`mcp.json`](mcp.json) points Claude Code at it and takes
the key from `RAGMUX_API_KEY`:

```bash
ANTHROPIC_BASE_URL=http://localhost:8765 ANTHROPIC_API_KEY="$RAGMUX_API_KEY" \
  claude --mcp-config mcp.json
```

To load it in your own project without the flag, copy the file there as `.mcp.json`; Claude
Code then asks you to approve the server. The MCP settings do not depend on the `ANTHROPIC_*`
variables, so they can be used with your usual model.

## What the CI workflow checks

With Claude Code `2.1.358` and the mock upstream: one non-interactive (`claude -p`) answer
through the gateway, the MCP server reported as connected, and the search tool in
`tools/list`.

## Not verified

- An interactive session and the `.mcp.json` approval prompt.
- A real provider, tool use by the model (the mock makes no tool calls), and a search over
  uploaded documents.
