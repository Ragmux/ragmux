# Ragmux Helm chart (beta)

Runs the gateway-only `-app` image of [Ragmux](https://github.com/Ragmux/ragmux) as a
`Deployment`, in front of a PostgreSQL that you run. The chart is beta: its values may
still change between releases.

It creates a `Deployment`, a `ClusterIP` `Service` and, with more than one replica, a
`PodDisruptionBudget`. It creates no database, no `Secret` and no `Ingress`.

## Requirements

- Kubernetes 1.23 or newer, Helm 3.8 or newer.
- PostgreSQL 14 or newer with the [pgvector](https://github.com/pgvector/pgvector)
  extension. If the database role may not create extensions, run `CREATE EXTENSION vector`
  once as a superuser. See
  [Database privileges](https://github.com/Ragmux/ragmux/blob/main/docs/configuration.md#database-privileges).

## Install

From a clone of the repository:

```sh
kubectl create namespace ragmux
kubectl -n ragmux create secret generic ragmux \
  --from-literal=DATABASE_URL='postgres://user:password@host:5432/ragmux?sslmode=require' \
  --from-literal=SECRET_KEY="$(openssl rand -hex 32)" \
  --from-literal=ADMIN_PASSWORD='<12 characters or more>'

helm install ragmux ./deploy/helm/ragmux -n ragmux --set existingSecret=ragmux
```

Back `SECRET_KEY` up: it encrypts the provider credentials in the database.
`ADMIN_PASSWORD` is optional; without it, whoever opens `/admin/` first creates the
administrator.

The pods read the `Secret` when they start. After changing it, run
`kubectl -n ragmux rollout restart deployment/ragmux`.

## Values

| Value | Default | Meaning |
|---|---|---|
| `existingSecret` | *(required)* | `Secret` with `DATABASE_URL`, `SECRET_KEY` and optionally `ADMIN_PASSWORD` |
| `secretKeys.databaseUrl`, `.secretKey`, `.adminPassword` | the variable names | key names inside that `Secret` |
| `replicaCount` | `2` | each replica opens up to `DB_MAX_CONNS` (10) connections |
| `image.repository` | `ghcr.io/ragmux/ragmux` | |
| `image.tag` | `<appVersion>-app` | only `-app` tags work with this chart |
| `extraEnv` | `[]` | other variables from the [configuration reference](https://github.com/Ragmux/ragmux/blob/main/docs/configuration.md), except those under [Not supported](#not-supported) |
| `extraVolumes`, `extraVolumeMounts` | `[]` | files for the gateway, such as a database CA certificate |
| `service.type`, `service.port` | `ClusterIP`, `8765` | |
| `resources` | `{}` | |
| `probes.startup`, `.liveness`, `.readiness` | see `values.yaml` | timings; the paths are `/healthz` and `/readyz` |
| `terminationGracePeriodSeconds` | `90` | |
| `preStopSleepSeconds` | `5` | wait before `SIGTERM`, so connections stop arriving first; Kubernetes 1.30 or newer, `0` turns it off |
| `podDisruptionBudget.enabled`, `.maxUnavailable` | `true`, `1` | only with more than one replica |

[`values.yaml`](values.yaml) also has the security contexts (non-root, read-only root
filesystem, no capabilities) and the scheduling settings.

## Not supported

`SECRET_KEY` and `DATABASE_URL` come from `existingSecret` only. The beta chart does not
support the `SECRET_KEY_FILE` and `DATABASE_URL_FILE` variables, or a Vault Transit or AWS
KMS key source (`SECRET_KEY_SOURCE`); it refuses them in `extraEnv`.

## Upgrades

Read the [changelog](https://github.com/Ragmux/ragmux/blob/main/CHANGELOG.md) and
[Rolling restarts and shutdown](https://github.com/Ragmux/ragmux/blob/main/docs/scaling.md#rolling-restarts-and-shutdown)
first, and take a database backup. Replicas are replaced one at a time, and the first new one
migrates the schema.
