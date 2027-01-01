# Vercel AI SDK

Ragmux `0.8.2`, `ai` `7.1.23` and `@ai-sdk/openai-compatible` `3.0.112` on Node `24.24.0`.
Start with the [common steps](../README.md#steps), then:

```bash
docker compose run --rm --build app
docker compose run --rm app "How many vacation days do I get?"
```

[`index.mjs`](index.mjs) sends the prompt twice, with `generateText` and with `streamText`.
To run it on the host instead (Node 22 or later):

```bash
npm ci
RAGMUX_API_KEY="$(sed -n 's/^RAGMUX_API_KEY=//p' .env | tail -n 1)" npm start
```

Use `createOpenAICompatible` from `@ai-sdk/openai-compatible`, which calls Chat Completions.
`RAGMUX_MODEL` is a route name on a project with
[routes](../../docs/providers.md#routing); otherwise any name works.

## What the CI workflow checks

With the mock upstream: the script in the Compose network, both calls.

## Not verified

- A real provider, tool calls, embeddings, and how the SDK reports a rate-limit or budget
  `429`.
