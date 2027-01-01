# Open WebUI

Ragmux `0.8.2` and Open WebUI `v0.14.3-slim`. Start with the [common steps](../README.md#steps),
then:

```bash
docker compose up -d --wait
```

Open <http://localhost:3000>, create the first account (it becomes the Open WebUI
administrator) and pick your `MODEL_NAME` in the model selector.

The connection comes from `OPENAI_API_BASE_URL=http://ragmux:8765/v1` and
`OPENAI_API_KEY`. Open WebUI reads them at its **first** start and then keeps them in its own
database. To change them later, edit the connection under **Settings → Admin →
Connections**, or remove the data with `docker compose down --volumes` (this also removes the
Ragmux data).

The model list is Ragmux's `GET /v1/models`: the connection's model name, plus the names of
the project's [routes](../../docs/providers.md#routing) if it has any.

## What the CI workflow checks

Through Open WebUI's HTTP API, with the mock upstream: account sign-up, the model list, and a
chat completion both streamed and not.

## Not verified

- Anything in the Open WebUI user interface, the **Connections** screen included.
- A real provider, tool calls, image input, and how a rate-limit or budget error is shown.
