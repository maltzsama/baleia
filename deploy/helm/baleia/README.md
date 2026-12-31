# Baleia

A self-hosted SQL IDE and lakehouse catalog manager for Trino. This chart runs the API, the worker and a migration job, and can run Trino with the catalog-store plugin.

Documentation: <https://baleia.galileostd.io/> · Source: <https://github.com/maltzsama/baleia>

## What you provide

The chart does not install Baleia's dependencies:

- a database for Baleia's own data: PostgreSQL, MySQL 8 or MariaDB (`DATABASE_URL`);
- [Temporal](https://temporal.io), self-hosted or Temporal Cloud (`config.TEMPORAL_HOST`);
- S3-compatible object storage for query results (`config.S3_*`), with credentials allowed to put, get, list and delete under `query-results/`. Results are deleted after `config.BALEIA_RESULT_RETENTION` (default `7d`), older ones at the first pass after an upgrade;
- an Ingress or a load balancer in front of the `baleia-api` Service (`config.PUBLIC_URL`).

## Choose the engine setup

Trino in the chart:

```yaml
trino:
  enabled: true
  plugin:
    version: "<plugin release>"
```

Your own Trino:

```yaml
config:
  TRINO_URL: https://trino.example.com:8443
```

No Trino (this is what the default values give, so turn the BI gateway off):

```yaml
biGateway:
  enabled: false
```

Without a Trino the BI gateway, data policies (`trino.dataPolicies`, `config.BALEIA_DATA_POLICIES=opa`) and query events are not available, and the render fails if one of them is on.

To use an OPA that you run yourself and that reads Baleia's bundle, set `config.BALEIA_DATA_POLICIES=opa` and leave `trino.dataPolicies.enabled` off. The Secret then needs `BALEIA_DATA_POLICY_SIGNING_KEY` and `BALEIA_OPA_TOKEN` ([data policies](https://github.com/maltzsama/baleia/blob/main/docs/data-policies.md#an-external-trino)).

To let the customer's own OPA govern (ADR 0033), set `config.BALEIA_DATA_POLICIES=external` and leave `trino.dataPolicies.enabled` off. Baleia's policy screens are read-only, every catalog is withheld from engines that do not ask that OPA, and no signing key, OPA token or sidecar is needed ([data policies](https://github.com/maltzsama/baleia/blob/main/docs/data-policies.md)).

The chart does not run SQE (experimental). To use one that you run, set `config.BALEIA_SQE_ENABLED: "true"` and add `BALEIA_SQE_SCOPE_KEY` to the Secret ([SQE](https://github.com/maltzsama/baleia/blob/main/docs/sqe.md)).

## Install

Put the credentials in a Secret (`JWT_SECRET`, `BALEIA_ENCRYPTION_KEY`, `DATABASE_URL`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`, `BALEIA_BI_GATEWAY_SECRET`) and name it in `existingSecret`. The API and the worker do not start without `BALEIA_ENCRYPTION_KEY`. `SMTP_PASSWORD` and `BALEIA_TRINO_DB_PASSWORD` are optional; add them when you use SMTP or the in-chart Trino. `BALEIA_BI_GATEWAY_SECRET` is needed only while the BI gateway is on.

The audit and query history cold copies and the data policy bundles can use credentials of their own, so that the one for query results does not reach them: add `BALEIA_COLD_S3_ACCESS_KEY` and `BALEIA_COLD_S3_SECRET_KEY`, or `BALEIA_DATA_POLICY_S3_ACCESS_KEY` and `BALEIA_DATA_POLICY_S3_SECRET_KEY`, to the Secret, and the matching `BALEIA_COLD_S3_*` or `BALEIA_DATA_POLICY_S3_*` settings to `config` ([storage credentials](https://github.com/maltzsama/baleia/blob/main/docs/operations.md#storage-credentials)).

For example:

```bash
kubectl create namespace baleia
kubectl -n baleia create secret generic baleia-secrets \
  --from-literal=JWT_SECRET="$(openssl rand -hex 32)" \
  --from-literal=BALEIA_ENCRYPTION_KEY="$(openssl rand -hex 32)" \
  --from-literal=DATABASE_URL='postgres://baleia:…@postgres:5432/baleia?sslmode=require' \
  --from-literal=S3_ACCESS_KEY='…' \
  --from-literal=S3_SECRET_KEY='…' \
  --from-literal=BALEIA_BI_GATEWAY_SECRET="$(openssl rand -hex 32)"
```

A minimal `values.yaml`, here with your own Trino:

```yaml
existingSecret: baleia-secrets

config:
  PUBLIC_URL: https://baleia.example.com
  TRINO_URL: https://trino.example.com:8443
  TEMPORAL_HOST: temporal-frontend.temporal.svc:7233
  S3_ENDPOINT: s3.example.com
  S3_BUCKET: baleia-results
  S3_USE_SSL: "true"
```

```bash
helm install baleia oci://ghcr.io/maltzsama/charts/baleia -n baleia -f values.yaml --version <version>
```

The migration job runs first. Open `PUBLIC_URL`: on the first visit, a setup wizard creates the admin account.

## Values

Every value is documented in `values.yaml` and validated by `values.schema.json`. The main groups:

| Value | What it controls |
|---|---|
| `image.*` | The Baleia image (API, worker and migration share one) |
| `existingSecret`, `secrets.*` | Where the credentials come from |
| `config.*` | The environment the API and worker read, as a ConfigMap |
| `trino.enabled` | Runs a Trino with the catalog-store plugin (authenticated, HTTPS only) |
| `biGateway.*` | The Trino-protocol gateway for BI tools |
| `redis.*` | The optional Redis the replicas share |

The full reference is in the [installation guide](https://baleia.galileostd.io/docs/install) and the [configuration reference](https://baleia.galileostd.io/docs/configuration). Read the upgrade notes in the [operations guide](https://baleia.galileostd.io/docs/operations) before moving between minor versions.
