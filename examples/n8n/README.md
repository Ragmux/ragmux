# n8n

Ragmux `0.8.2` and n8n `3.7.9`. Start with the [common steps](../README.md#steps), then:

```bash
docker compose up -d --wait
```

## Import the credential and the workflow

[`workflow.json`](workflow.json) is a manual trigger, a Basic LLM Chain and an **OpenAI Chat
Model** node. Import it with a credential that holds the project key, and run it:

```bash
key="$(sed -n 's/^RAGMUX_API_KEY=//p' .env | tail -n 1)"
KEY="$key" jq -n '[{id: "ragmuxCredential", name: "Ragmux", type: "openAiApi",
  data: {apiKey: env.KEY, url: "http://ragmux:8765/v1"}}]' |
  docker compose exec -T n8n sh -c 'umask 077 && cat >/tmp/credential.json'
docker compose exec -T n8n n8n import:credentials --input=/tmp/credential.json
docker compose exec -T n8n rm /tmp/credential.json
docker compose exec -T n8n n8n import:workflow --input=/workflows/ragmux-chat.json
docker compose exec -T -e N8N_RUNNERS_BROKER_PORT=5690 n8n n8n execute --id=ragmuxChat
```

The workflow is also in the editor at <http://localhost:5678>, after you create the n8n owner
account.

## Setting up the node yourself

- Credential **OpenAI**: **API Key** is the `sk-proj-…` key, **Base URL** is
  `http://ragmux:8765/v1`.
- Node **OpenAI Chat Model**: **turn "Use Responses API" off.** It is on by default, and
  Ragmux serves Chat Completions, not `/v1/responses`.
- **Model**: choose **ID** and type your model or route name. A project without routes accepts
  any name.

## What the CI workflow checks

With the mock upstream: the two imports and one execution of the workflow from the command
line.

## Not verified

- Anything in the n8n editor, including the credential form, its connection test and the model
  dropdown.
- A real provider, the AI Agent node and tool calls, streaming, and how a rate-limit or budget
  error is shown.
