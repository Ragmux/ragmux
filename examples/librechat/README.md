# LibreChat

Ragmux `0.8.2`, LibreChat `v0.9.0` and MongoDB `8.0.20`. Start with the
[common steps](../README.md#steps). LibreChat also needs four secrets; append them to `.env`:

```bash
{
  echo "JWT_SECRET=$(openssl rand -hex 32)"
  echo "JWT_REFRESH_SECRET=$(openssl rand -hex 32)"
  echo "CREDS_KEY=$(openssl rand -hex 32)"
  echo "CREDS_IV=$(openssl rand -hex 16)"
} >> .env
docker compose up -d --wait
```

Open <http://localhost:3080>, register an account and choose the **Ragmux** endpoint.

The endpoint is in [`librechat.yaml`](librechat.yaml). `fetch: true` reads the model list from
Ragmux's `GET /v1/models`; the `default` list is the fallback.

This setup is for a machine you alone use: registration is open, no mail is verified and
MongoDB runs without authentication, reachable only from these containers.

## What the CI workflow checks

Through LibreChat's HTTP API, with the mock upstream: registration and login, the model list
fetched from Ragmux, and one chat message answered and stored in the conversation.

## Not verified

- Anything in the LibreChat user interface.
- A real provider, conversation titles (`titleConvo` is off), file upload, tool calls, and how
  a rate-limit or budget error is shown.
