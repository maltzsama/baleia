# Operations

How to monitor Baleia: what it exposes, how to scrape it, and what to do when an alert fires.
The metrics catalog and its rules come from #87.

This guide uses the chart's default resource names, such as `baleia-api` and
`baleia-trino`. They come from the chart's name, not from the release's, and
change only with `nameOverride` or `fullnameOverride`.

## Store migrations (ADR 0020)

Baleia's own schema is defined by GORM models and evolved by versioned Go migrations in `internal/store`; there are no SQL migration files.

- `make store-migrate` (or `/migrate -cmd=store-up` in the image) applies the pending migrations. The API also applies them on start; the worker does not wait for them, so its first jobs may fail against the old schema until the API is up, and Temporal retries them.
- `make store-migrate-status` (`-cmd=store-status`) prints the applied and pending versions; `make store-migrate-down` rolls back the last safe migration.
- The chart runs the migrations in a plain Job (`baleia-migrate-<revision>`), not a Helm hook, so `helm upgrade` alone reports `deployed` even when that Job keeps failing. In automation use `helm upgrade --wait --wait-for-jobs`, which fails the upgrade when the Job does.
- A store created by the former goose migrations is adopted as the baseline on the first `store-up`: the existing schema is recorded and only newer Go migrations run.

`DATABASE_URL` selects the backend: a `postgres://` URL or the MySQL/MariaDB go-sql-driver DSN; see [Store backend](configuration.md#store-backend) for the DSNs and caveats. The query-execution path (Trino and the direct engines) is unaffected.

The migration numbers in the upgrade notes below (`00060`, `00062`–`00077`, …) are historical: they describe the goose schema at those releases. Upgrades from a goose-managed version run through the baseline adoption above; no manual SQL step is needed.

## Upgrading to 0.14.0

Two store migrations run (37 and 38). The first adds two columns to
`query_statements`, the second creates `query_result_keys`; no row is rewritten.

| Change | Effect | Action |
|---|---|---|
| The live stream of an execution follows who may read it | The WebSocket stream answers 404 to a member who did not run the execution and is not the workspace owner or an administrator | None |
| Every read of a stored result is audited | `results.download` now also covers `GET .../results` and the agent tools | None |
| Only who ran a query reads its stored rows | Workspace owners and administrators still see the execution, its SQL, status and metrics, and get `403 results_runner_only` on the rows | None. Whoever needs the data runs the query |
| Engine error messages can quote data values | The message of a failed statement is shown only to who ran it; others get the error code and position | None |
| The monitoring query detail drops others' error messages | An administrator gets the engine's error message only for their own queries | None |
| Stored rows are read only under the same [data policies](data-policies.md#stored-results) | With `BALEIA_DATA_POLICIES=opa`, results stored before the upgrade are refused (`results_policy_changed`) to anyone a policy applies to | Run the query again |
| The API and the worker need `BALEIA_ENCRYPTION_KEY` | Neither starts without it, also on an install with no stored credentials | Generate one (`openssl rand -hex 32`) and give both the same value before upgrading |
| Stored results are deleted after `BALEIA_RESULT_RETENTION` (default `7d`) | The first pass of [result retention](#result-retention) after the upgrade deletes every older result | To keep them longer, set it before upgrading |
| The results credential lists and deletes under `query-results/` | Without `s3:ListBucket` and `s3:DeleteObject` the daily pass fails | Grant them ([Storage credentials](#storage-credentials)) |
| Stored query results are [encrypted](secrets.md#query-results-at-rest) | New results are written as `.arrow.enc`; older ones are read as they are until retention deletes them. A result that is no longer kept answers `404 results_expired` | Roll out the API before the worker: an API of the previous version cannot read an encrypted result |
| A catalog on the same warehouse as one with published [data policies](data-policies.md) is left out of [SQE](sqe.md) (#1563) | SQE refuses statements on it. On Trino it still reads the data without those policies | Settle the pair: see below |
| Pairs of this kind are shown | The data policy screen, the publish and the rollback name both catalogs. The warning itself refuses nothing; a first publish into a pair is still refused, as is the rollback described below | None |

Upgrade the API and the worker together: a worker of the previous version
records nothing, so its results are refused to anyone a policy applies to.

**To settle a pair**, remove one of the two catalogs. A removed catalog with
published policies still holds its warehouse, so to remove that one, delete its
policies and publish first. Once the removal of all the policies of a catalog
is published, rolling back to them is refused as a first publish until the pair
is settled.

## Upgrading to 0.13.0

Three store migrations run (34 to 36). They change constraints and add one column; no row is rewritten. Most deployments have nothing to do:

| Change | Effect | Action |
|---|---|---|
| Baleia can run without Trino (#1425) | A release that names no Trino no longer renders with the default values | Only then: [Upgrading without Trino](#upgrading-without-trino-1425) |
| The chart passes the keys of an OPA you run yourself (#1500) | With `secrets.create` and `config.BALEIA_DATA_POLICIES=opa`, the chart does not render without `secrets.values.BALEIA_DATA_POLICY_SIGNING_KEY` and `secrets.values.BALEIA_OPA_TOKEN` | Set both ([data policies](data-policies.md)). With `existingSecret`, check that the Secret has both keys |
| Redis has its own pull policy (#1519) | `redis.image.pullPolicy` is `IfNotPresent` and no longer follows `image.pullPolicy` | Set it if you need another policy |
| Metadata syncs read the views of Iceberg REST catalogs (#1415) | Views appear in the data explorer after the next sync | None |
| Usage, history and lineage follow the catalog each statement used (#1522) | Before, a table named after a `USE`, or with its catalog, could be stored under the wrong one | None. Runs recorded before the upgrade are not corrected |
| [SQE](sqe.md) is available as an experimental engine | It is off until you set `BALEIA_SQE_ENABLED` | None |

**The compose stack** moves Polaris from 1.6 to 1.10, which refuses a database created by the older version. If you keep your volumes, run the migration in [Polaris upgrade](development.md#polaris-upgrade) before `make up`.

### Upgrading without Trino (#1425)

Read this before `helm upgrade` if your release sets neither `trino.enabled` nor `config.TRINO_URL`. Before, Baleia looked for a Trino at `http://localhost:8088`. Now it runs without Trino.

| Change | Effect | Action |
|---|---|---|
| The BI gateway needs a Trino (#1425) | The gateway is on by default, so without a Trino the chart refuses to render | Set `config.TRINO_URL`, or set `biGateway.enabled: false`. See [Choose the engine setup](install.md#choose-the-engine-setup) |
| An empty `TRINO_URL` means no Trino (#1425) | The API removes the default engine it created itself if nothing uses it. The engine stays if it has catalogs, query history, BI keys or limits | None, or set `TRINO_URL` if you do have a Trino |

## Upgrading to 0.6.5

Read this before `helm upgrade` from 0.6.x. The connections dialer no longer
hardcodes its network policy (#782): the built-in denial of loopback,
link-local/cloud metadata (`169.254.169.254`), `0.0.0.0/8` and the private
ranges is gone, and the `system_owned`/managed-dialer split (#609/#689/#690/#694)
is removed. What a connection may or may not reach is now entirely the
operator's policy, set with `BALEIA_CONNECTIONS_DENY_CIDRS` and
`BALEIA_CONNECTIONS_ALLOW_CIDRS`.

The Helm chart ships these as **values**, not code:

| Setting | Chart default | Note |
|---|---|---|
| `BALEIA_CONNECTIONS_DENY_CIDRS` | `127.0.0.0/8,::1/128,0.0.0.0/8,::/128` | Deny wins over allow |
| `BALEIA_CONNECTIONS_ALLOW_CIDRS` | _(unset)_ | If set, only these may be dialed |

Cloud-metadata ranges are **not** in the chart default. If your deployment
relied on the old built-in metadata denial, add your cloud's metadata range to
`BALEIA_CONNECTIONS_DENY_CIDRS` before upgrading (e.g. `169.254.0.0/16` on
OKE/AWS). Deployments that reached their own internal databases or catalog
managers (Polaris, Postgres, …) through the managed dialer no longer need any
flag: with the defaults those ranges are reachable.

## Upgrading to 0.6.0

Read this before `helm upgrade` from 0.5.x. Migrations 00062 to 00072 add the
workload queues and rules, statement references (lineage, popular tables and
join suggestions), engine external URLs and the Trino resource-group tables;
migration 00074 adds the identity-provider tokens of OIDC sign-ins (#648),
00075 the workspace roles, 00076 service accounts and 00077 the source of a
workspace role (#653).
They apply as described for 0.4.0 below. Executions already running finish on
`QueryExecutionWorkflowV3`, which the worker still runs, so there is nothing
to drain.

### 1. Behavior changes

These take effect with their defaults:

| Change | Effect | To keep the old behavior |
|---|---|---|
| Private ranges denied (#609) | User-owned connections can no longer reach RFC1918, `100.64.0.0/10` or IPv6 ULA addresses. The default Trino cluster (`TRINO_URL`), the monitor and the binder are not affected | List the ranges in `BALEIA_CONNECTIONS_ALLOW_CIDRS` |
| Connections are admin-only (#610) | Only admins create, edit and test connections | `BALEIA_CONNECTIONS_CREATE=everyone` |
| Executions are scoped (#611) | Members see their own executions and results; workspace owners and admins see all | — |
| Space and retriever writes (#612, #613) | Creating spaces and changing retrievers need a workspace owner or admin | — |
| Grants carry no read/write level (#651) | A catalog linked to a workspace stays reachable by its members only, but no session is read-only because of the link; the catalog manager decides what each member may read or write. `permission` is gone from the grant API and from workspace targets; the unused column stays in the database until #654 | — |
| Connection and binding flags (#651) | `default_readonly`, stored but never enforced, is gone from the connection API; Unity bindings are no longer flagged as unable to write (`writes_supported`), since Unity decides | — |
| Authenticated bundled Trino (#647) | The in-chart and compose Trino require HTTPS and a password; Baleia logs in with `BALEIA_TRINO_PASSWORD`. The chart refuses to render without `secrets.values.BALEIA_TRINO_PASSWORD` (with `existingSecret`, add the key), and `TRINO_URL` defaults to the HTTPS port 8443. Clients other than Baleia, such as a BI tool or a scraper on port 8080, are refused | Set `trino.auth.enabled=false` (not recommended) |
| Per-user identity (#648) | Off by default: catalogs keep acting as the connection's account until an admin turns on **Per-user identity** on a Polaris, Unity, Lakekeeper or Iceberg REST connection. OIDC sign-ins now keep the identity provider's tokens, sealed with `BALEIA_ENCRYPTION_KEY` (migration 00074) | — |
| Workspace roles (#653) | Members have a workspace role: team owners are admins and team members editors, as before, and workspace admins can change them or share personal workspaces (migration 00075). A space entry no longer raises a member above their workspace role: an editor named manager of a space is an editor there. Editors now create retrievers, which needed a workspace owner (#613); documenting tables needs an editor | Give the member the admin role in the workspace |
| Service accounts and group roles (#653) | New and off until used: an admin creates service accounts (migration 00076), and a provider's `workspace_mapping` sets workspace roles at each sign-in (migration 00077). A role a workspace admin set by hand wins over one from a group | — |
| Agents follow roles (#653) | An external agent acts with its owner's workspace role. A viewer's agent stays read-only, but the agent of an editor or admin can now run write statements (DDL and DML), where agents were always read-only. Catalog management stays refused, the built-in assistant stays read-only, and the catalog manager still decides what the agent may write. A queued write is rechecked when its session opens | Make the owner a viewer of the workspace |
| Catalog names (#617) | `trino_catalog_name`, `connector` and `engine_catalog_name` must match `^[a-z][a-z0-9_]{0,62}$` on write | — |

Before upgrading, check that no connection users rely on points at a private
address, or allow its range first.

### 2. Workload management is opt-in

The queues, rules and classes of [workload management](guides/workload.md)
stay off until `BALEIA_WORKLOAD_ENABLED=true`. When you turn them on, each
class's runtime timeout replaces `BALEIA_STATEMENT_TIMEOUT` and
`BALEIA_EXECUTION_TIMEOUT` for that class (5 minutes for `interactive` by
default), so review **Settings → Workload** first.
[Managed Trino resource groups](#managed-trino-resource-groups-a-5) are a
separate, per-engine switch.

### 3. Index the existing history (optional)

Popular tables and join suggestions are built from query history, and lineage
from each statement's references. New runs are indexed as they finish. To
index the history from before the upgrade, run the one-off backfill from a
checkout of the release tag; it skips statements that are already indexed and
can be re-run:

```bash
go run ./cmd/backfill-references --database-url "$DATABASE_URL"
```

### 4. New settings

New and all optional: `BALEIA_WORKLOAD_ENABLED`,
the `BALEIA_WORKLOAD_ADAPTIVE_*` thresholds and
`BALEIA_TRINO_RESOURCE_GROUPS_ENVIRONMENT`. `BALEIA_CONNECTIONS_CREATE` now
defaults to `admins` (it was `everyone`), and `BALEIA_CONNECTIONS_ALLOW_CIDRS`
now also opens the internal ranges. See [configuration.md](configuration.md).


## Bundled Trino security configuration

The files that make the in-chart Trino safe (#992) — `config.properties`, the
base access-control file, `baleia-catalog-guard.properties`, `baleia-rules.json`
and `password-authenticator.properties` — live in one **immutable** ConfigMap
whose name carries a hash of its content (`baleia-trino-config-<hash>`).
Editing it in place is impossible:

- To change any of them, change the chart values or the files and run
  `helm upgrade`. Different content renders a new ConfigMap name and rolls the
  coordinator with it; the previous ConfigMap is not reused.
- Do not patch the ConfigMap, the Secrets, the Deployments or the pods in the
  Trino namespace by hand. Only the deployment pipeline and operators may write
  them; the Baleia and Trino service accounts never do. A manual edit either
  fails (`immutable: true`) or is reverted on the next `helm upgrade`.

Editing a security file in place and restarting the coordinator could drop the
catalog guard or allow impersonation, which is why the chart ties the content to
a release instead.

## Rotating the bundled Trino password or certificate

The in-chart Trino (#647) builds its password file and its keystore when its
pod starts; the API and the worker read `BALEIA_TRINO_PASSWORD` and the CA
when they start. Changing either one without restarting all three leaves
Trino refusing Baleia's login, or serving a certificate Baleia does not trust.
Schedule the change, since requests fail between the restarts:

1. Update the value: `secrets.values.BALEIA_TRINO_PASSWORD` (or that key in
   `existingSecret`), or the TLS Secret (`trino.auth.tls.existingSecret`, or
   delete the chart's `baleia-trino-tls` Secret so the next upgrade
   generates a new CA and certificate).
2. Apply it with `helm upgrade`. With `secrets.create`, a new password
   already restarts Trino.
3. Restart the three Deployments in one go:

   ```bash
   kubectl -n <ns> rollout restart deploy/baleia-trino deploy/baleia-api deploy/baleia-worker
   ```

The chart's TLS Secret is generated once and kept across upgrades
(`helm.sh/resource-policy: keep`). A render without access to the cluster,
such as `helm template`, generates a new one; apply such output only together
with the restart above.

## Rotating the encryption key

1. Move the value of `BALEIA_ENCRYPTION_KEY` to `BALEIA_ENCRYPTION_KEY_PREVIOUS`, set a new `BALEIA_ENCRYPTION_KEY` (`openssl rand -hex 32`), and roll out the API and the worker. Both read with either key and write with the new one.
2. Once every pod runs with the new key, run `make migrate-credentials`, or `/migrate -cmd=credentials` in the image. It re-seals the connection credentials and the data key of every stored query result, the latter in batches, and logs `result keys re-sealed` with how many were re-sealed, already current and failed. It can be run again at any time.
3. When it reports no failures, remove `BALEIA_ENCRYPTION_KEY_PREVIOUS`. What was left on the old key cannot be read from then on.

## Rotating the SQE scope key

SQE is experimental and off unless `BALEIA_SQE_ENABLED` is `true` (ADR 0032).
The keys are loaded and published whenever they are set.

Baleia signs the catalog scope with `BALEIA_SQE_SCOPE_KEY`. It publishes the
public keys at `<Baleia URL>/api/v1/sqe/scope/jwks.json`. The second key,
`BALEIA_SQE_SCOPE_KEY_SECONDARY`, is published and never signs.

That address must be HTTPS. SQE refuses any other unless its own
`allow_insecure_jwks` is on. Keep it off: with it, anyone on the network path
could substitute the key.

SQE only knows the published keys. During a rollout, pods of two steps run side
by side. So every pod must publish a key before any pod signs with it. Finish
each step before you start the next.

In the commands, `<api>` and `<worker>` are the chart's Deployments:
`baleia-api` and `baleia-worker`, unless you set `fullnameOverride` or
`nameOverride`.

Make the new key:

```bash
openssl ecparam -name prime256v1 -genkey -noout -out sqe-new.pem
```

1. Add the new key as the secondary and roll out:

   ```bash
   helm upgrade <release> <chart> -n <ns> -f values.yaml \
     --set-file secrets.values.BALEIA_SQE_SCOPE_KEY=sqe-old.pem \
     --set-file secrets.values.BALEIA_SQE_SCOPE_KEY_SECONDARY=sqe-new.pem
   kubectl -n <ns> rollout status deploy/<api>
   kubectl -n <ns> rollout status deploy/<worker>
   ```

   Run the two `rollout status` commands after each step.

2. Swap the two and roll out:

   ```bash
   helm upgrade <release> <chart> -n <ns> -f values.yaml \
     --set-file secrets.values.BALEIA_SQE_SCOPE_KEY=sqe-new.pem \
     --set-file secrets.values.BALEIA_SQE_SCOPE_KEY_SECONDARY=sqe-old.pem
   ```

3. Remove the old key and roll out. The empty value also clears a secondary that
   `values.yaml` sets:

   ```bash
   helm upgrade <release> <chart> -n <ns> -f values.yaml \
     --set-file secrets.values.BALEIA_SQE_SCOPE_KEY=sqe-new.pem \
     --set-string secrets.values.BALEIA_SQE_SCOPE_KEY_SECONDARY=
   ```

With `secrets.create`, a changed key restarts the API and worker by itself. With
`existingSecret`, or an `@baleia-secret` reference in `config`, change the value
where it is kept. Then restart the pods at each step:

```bash
kubectl -n <ns> rollout restart deploy/<api> deploy/<worker>
```

**A leaked key.** Skip the steps. Make the new key the primary, remove the old
one at once, as in step 3. Some statements may be refused during the rollout. SQE
caches the key set for 15 minutes. It fetches it again when it sees an unknown
key id, at most every 30 seconds. It still accepts a key that left the set for
up to 5 more minutes after its next successful fetch. So expect SQE to accept
the old key until its cache expires, plus those minutes. To drop it at once,
restart SQE after the rollout ends.

## Upgrading to 0.4.0

Read this before `helm upgrade` from 0.3.x. Migrations 00060 and 00061 add
the maintenance parameters and the table health metrics. Both the `migrate`
job and the API apply pending migrations when they start; the worker does
not wait for them, so its first jobs can fail against the old schema until
the API is up, and Temporal retries them.

### 1. Drain running queries

0.3.x runs queries on `QueryExecutionWorkflowV2`; 0.4.0 only has its
successor. A query still running when the new worker starts cannot finish:
its execution stays "running". Drain them before upgrading:

1. Cancel the long queries you do not want to wait for, from **SQL →
   History**, while 0.3.x still runs.
2. Stop new submissions by scaling the API down. The 0.3.x worker keeps
   running and finishes what is left:

   ```bash
   kubectl -n baleia scale deployment/baleia-api --replicas=0
   ```

3. Wait until no query is running:

   ```bash
   temporal workflow count \
     --query 'WorkflowType="QueryExecutionWorkflowV2" AND ExecutionStatus="Running"'
   ```

4. Run `helm upgrade`, which brings the API back on 0.4.0.

#### Queries left behind

If the count was not zero when the new worker started, those queries are
stuck: the 0.4.0 worker cannot run them, and terminating a workflow skips
its cleanup. Close them by hand:

1. Terminate the workflows. The command starts a batch job; repeat the count
   above until it is 0 before going on:

   ```bash
   temporal workflow terminate --reason "upgrade to 0.4.0" \
     --query 'WorkflowType="QueryExecutionWorkflowV2" AND ExecutionStatus="Running"'
   ```

2. Stop what may still run on the engines. Each stuck statement keeps its
   engine handle; on Trino, kill it with
   `CALL system.runtime.kill_query(query_id => '<engine_query_id>', message => 'upgrade')`.
   Otherwise it ends at the engine's own statement timeout.

   ```sql
   SELECT s.execution_id, s.position, s.engine_query_id, s.query_handle
   FROM query_statements s JOIN query_executions e ON e.id = s.execution_id
   WHERE e.status = 'running' AND s.status = 'running';
   ```

3. Close the statements, then the executions (the workflow ID of an
   execution is `exec-<execution id>`):

   ```sql
   BEGIN;
   UPDATE query_statements s
   SET status = CASE s.status WHEN 'pending' THEN 'skipped' ELSE 'cancelled' END,
       finished_at = now()
   FROM query_executions e
   WHERE e.id = s.execution_id AND e.status = 'running'
     AND s.status IN ('pending', 'running');
   UPDATE query_executions SET status = 'cancelled', finished_at = now()
   WHERE status = 'running';
   COMMIT;
   ```

   Run this only after the drain, while no 0.4.0 query has started yet, or
   narrow it to the stuck executions with `AND e.id IN (…)`.

### 2. Trino 484 needs plugin 0.10.2 or later

The chart's Trino image is now `trinodb/trino:484`. The catalog-store plugin
is built per Trino version. Set `trino.plugin.version` to `0.10.2` or later
(and `config.BALEIA_PLUGIN_VERSION`, whose default is `0.10.2`): below that
the guard does not enforce the catalog scope. Data policies need `0.11.0` or
later, which ships the OPA policy. An older plugin does not load on 484.

### 3. Managed Iceberg catalogs are re-created once

Managed Iceberg catalogs gain `iceberg.expire-snapshots.min-retention` and
`iceberg.remove-orphan-files.min-retention` (`BALEIA_ICEBERG_MAINTENANCE_MIN_RETENTION`,
default `1h`). The new properties change each catalog's version, so a
reconcile re-creates every managed Iceberg catalog on its engine once;
queries on a catalog fail briefly while it is re-created. Until then the
catalog keeps Trino's 7-day floor, and table maintenance refuses shorter
retentions.

Reconciliation is not automatic unless `BALEIA_RECONCILE_INTERVAL` is set
(the worker's boot run is a dry run). Run it from **Engines → (the engine) →
Apply reconcile**, or `POST /api/v1/engines/{id}/reconcile?dry_run=false`.
A run applies at most `BALEIA_RECONCILE_MAX_ACTIONS` changes (20); repeat it
until the run reports nothing left. See [Binding
reconciliation](#binding-reconciliation).

### 4. API and UI changes

- `TableHealth.needs_orphan_cleanup` is removed: read `due_operations`
  (orphan cleanup is now due when its maximum interval passes).
- Profile and API keys moved to `/profile` and `/profile/api-keys`; the old
  `/settings/profile` and `/settings/api-keys` answer 308.
- Monitoring's table health lists source Iceberg catalogs only.

### 5. New settings

All are optional. One group changes behavior with its defaults: Baleia's own
database sessions are now bounded, with a 1-minute statement timeout
(`BALEIA_DB_STATEMENT_TIMEOUT`), a 30-second lock timeout
(`BALEIA_DB_LOCK_TIMEOUT`) and a 1-minute idle-in-transaction timeout
(`BALEIA_DB_IDLE_IN_TX_TIMEOUT`) for the api and worker (the migrate job is
not bounded); raise them if a large installation hits them. The rest keep the previous behavior when unset: `BALEIA_LOG_LEVEL`,
`BALEIA_MAINTENANCE_MAX_CONCURRENT_RUNS`,
`BALEIA_ICEBERG_MAINTENANCE_MIN_RETENTION`, the other pool and HTTP timeouts
(`BALEIA_DB_*`, `BALEIA_HTTP_*`), `BALEIA_LOB_MAX_BYTES`,
`BALEIA_SECRET_FILE_BASE_DIR`, `BALEIA_PPROF_ADDR`, `WORKER_HEALTH_PORT`,
`POLARIS_CLIENT_ID`/`POLARIS_CLIENT_SECRET` and, for query events,
`BALEIA_TRINO_EVENTS_TOKEN` (`trino.queryEvents.enabled`). See
[configuration.md](configuration.md).

## Cluster monitoring (Trino)

The **Monitoring → Cluster** tab reads the coordinator's web UI API (`/ui/api/stats` and `/ui/api/worker`) as the service account (`BALEIA_TRINO_ADMIN_USER` and its password): it logs in at `/ui/auth/login`, keeps the session cookie in memory and logs in again when it expires. From it the page shows running drivers, processors, reserved memory, the rows read, bytes read and CPU time per second, and a table of the nodes with each one's heap, memory pool and CPU.

- The input rows, bytes and CPU time are totals over the queries the coordinator still remembers. Baleia stores them as they are and shows the difference between two samples as a rate; a total that went down (old queries were forgotten) gives no rate for that sample.
- If the web UI is disabled (`web-ui.enabled=false`) or uses another authentication, the monitor falls back to the REST API: the cards and the node table are empty ("The nodes are not reported") and nothing else changes. It tries the UI again every five minutes.
- The service account must be allowed to read system information and to view every query. With the bundled access control it is; with the OPA data policies the `baleia_admin` identity is in `trusted_identities` and passes (`deploy/opa/baleia/trino`, covered by `opa test`). A custom access control must grant `ReadSystemInformation`, `ViewQueryOwnedBy` and `FilterViewQuery` to it.
- The chart sets `web-ui.enabled=true` and, with Trino authentication on, signs the session cookie with `web-ui.shared-secret` taken from the `baleia-trino-internal` Secret, so a session survives a coordinator restart. The compose stack leaves Trino's random per-start key: its default shared secret is public and would let anyone forge a session.
- Cluster samples are kept for seven days and pruned at most once an hour. The poll interval (**Settings → Monitoring**, 5 s to 10 min) sets how many samples that is.

## Endpoints

| Process | Endpoint | Notes |
|---|---|---|
| API | `GET /metrics` on the API port (`8080`) | Behind `BALEIA_METRICS_ENABLED` (default `true`) |
| Worker | `GET /metrics` and `GET /healthz` on `BALEIA_WORKER_METRICS_ADDR` (default `:9090`) | Its own listener, separate from the health port `8081` |

When `BALEIA_METRICS_TOKEN` is set, both endpoints require `Authorization: Bearer <token>`. In the chart, the token is the optional Secret key `BALEIA_METRICS_TOKEN` (`secrets.values` or `existingSecret`); the chart refuses it under `config`.
Metrics are never behind the user JWT, because Prometheus cannot log in.

Each process exports these families:
- `baleia_*`: Baleia's own catalog (`internal/metrics`).
- `temporal_*`: the Temporal SDK's own metrics, reported into the same registry. These cover workflow and activity counts, latencies and poller stats.
- The Go runtime (`go_*`) and process (`process_*`) collectors.

Label values are bounded:
- no catalog, table, user, workspace or execution identifiers;
- no SQL;
- `route` is the chi route template (`/api/v1/workspaces/{id}/executions`);
- requests no route served use `route="unmatched"`.

`TestLabelAllowList` and `TestNoForbiddenValues` enforce this.

## Scraping

The chart annotates both pods with `prometheus.io/scrape`, `prometheus.io/port` and `prometheus.io/path`.
The rules in [`deploy/prometheus/alerts.yml`](../deploy/prometheus/alerts.yml) expect two jobs:
- `baleia-api`;
- `baleia-worker`.

Name them after the pod's `app.kubernetes.io/component` label:

```yaml
scrape_configs:
  - job_name: baleia
    kubernetes_sd_configs:
      - role: pod
    relabel_configs:
      - source_labels: [__meta_kubernetes_pod_label_app_kubernetes_io_name, __meta_kubernetes_pod_annotation_prometheus_io_scrape]
        regex: baleia;true
        action: keep
      - source_labels: [__address__, __meta_kubernetes_pod_annotation_prometheus_io_port]
        regex: ([^:]+)(?::\d+)?;(\d+)
        replacement: $1:$2
        target_label: __address__
      - source_labels: [__meta_kubernetes_pod_annotation_prometheus_io_path]
        target_label: __metrics_path__
      - source_labels: [__meta_kubernetes_pod_label_app_kubernetes_io_component]
        replacement: baleia-$1
        target_label: job
    # With BALEIA_METRICS_TOKEN set:
    # authorization:
    #   credentials_file: /etc/prometheus/baleia-metrics-token
```

How to load the rules:
- **Prometheus:** list `deploy/prometheus/alerts.yml` under `rule_files`.
- **Prometheus Operator:** copy its `groups` into a `PrometheusRule`'s `spec.groups`.

CI runs `promtool check rules` and `promtool test rules deploy/prometheus/alerts_test.yml`.

## Metrics catalog

| Domain | Metrics | Labels |
|---|---|---|
| HTTP (API) | `baleia_http_requests_total`, `baleia_http_request_duration_seconds`, `baleia_http_inflight_requests` | `route`, `method`, `status_class` |
| Auth (API) | `baleia_auth_attempts_total` | `kind` (`password`, `oidc`, `refresh`), `outcome` (`success`, `invalid_credentials`, `rate_limited`, `error`) |
| Authz (API) | `baleia_authz_denials_total` | `resource`, `reason` (`not_found`, `forbidden`) |
| Engines (worker) | `baleia_engine_statements_total`, `baleia_engine_statement_duration_seconds`, `baleia_engine_errors_total`, `baleia_engine_rows_returned_total`, `baleia_engine_result_bytes_total` | `engine` (engine kind), `outcome`, `code` |
| Schedules (worker) | `baleia_schedule_last_success_timestamp_seconds`, `baleia_schedule_interval_seconds` (the two Lens pollers) | `schedule` |
| Retention (worker) | `baleia_retention_oldest_partition_start_timestamp_seconds`, `baleia_retention_allowed_age_seconds` | `stream` (`audit`, `query_history`) |
| Catalogs (API) | `baleia_catalog_ddl_total`, `baleia_catalogs_by_state` | `action` (`create`, `replace`, `drop`), `outcome`, `state` |
| Audit (API, worker) | `baleia_audit_write_failures_total` | — |
| Metadata (worker) | `baleia_metadata_sync_duration_seconds`, `baleia_metadata_staleness_seconds_max` (the stalest enabled catalog; no catalog label) | `outcome` |
| Search (API) | `baleia_search_requests_total`; the zero-result rate is `sum by (kind) (rate(baleia_search_requests_total{outcome="empty"}[1h])) / sum by (kind) (rate(baleia_search_requests_total[1h]))` | `kind` (`metadata`, `docs`, `content`, `federated`), `outcome` (`hit`, `empty`); never the query text |
| Storage | `baleia_storage_operations_total`, `baleia_storage_bytes_total` | `operation` (`put`, `get`), `outcome` |
| Database pool | `baleia_db_pool_acquired_conns`, `baleia_db_pool_idle_conns`, `baleia_db_pool_max_conns`, `baleia_db_pool_acquire_duration_seconds` | `process` (`api`, `worker`) |
| Build | `baleia_build_info` | `version`, `commit` |

A metric is registered only where something produces it. Binding reconciliation
(`baleia_catalog_reconcile_actions_total`) with #37.

## Audit trail

Security and data operations are recorded in `audit_events` (#45): who (`actor_kind`,
`actor_id`, `auth_method`), what (`action`, `resource_type`, `resource_id`, `workspace_id`), how
it ended (`outcome`, `reason`) and from where (`request_id`, `client_ip`, `user_agent`). Field
changes are kept in `changes`, with secret values stored as `***`. `GET /api/v1/audit/events`
lists them, newest first: admins see every event, anyone else only their own.

- **Append-only:** enforced by convention (the recorder only inserts); ADR 0020 removed the
  trigger.
- **Best-effort:** a failed write never fails the user's request. It is logged with
  `error_code=audit_write_failed` and counted in `baleia_audit_write_failures_total`
  ([BaleiaAuditWriteFailures](#baleiaauditwritefailures)).
- **Partitions:** the table is partitioned by UTC day (native `RANGE` where the engine has it,
  ADR 0024 and 0026), with partition names ending in `yyyymmdd` (`audit_events_20261101`). The
  `audit-partitions` schedule, daily, keeps the partitions `BALEIA_PARTITION_DAYS_AHEAD` days
  past today (14 by default) and never drops one. On PostgreSQL, history that was older than 46
  days when migration 14 converted it has one partition per month instead, ending in `yyyymm`
  (ADR 0037). PostgreSQL has no default partition: an event
  whose day has no partition fails to write, so the horizon is how long the schedule can stay
  down before writes start failing.
- **Retention:** `BALEIA_AUDIT_RETENTION` (45 days by default, at least 1 day). The
  `audit-retention` schedule, weekly by default, drops a partition only after the cold
  offload has sealed every day of it and each day's manifest validates; it is fail-closed and never drops
  data that has not been offloaded, unless the stream opts out (see the next section). Audit older
  than the window lives only in the cold store, so the bucket's lifecycle and legal-hold policy is
  what keeps the audit trail for compliance.
- **Manual prune:** `migrate -cmd=audit-prune -before=YYYY-MM-DD` (or `YYYY-MM` for the first of
  a month) drains the same gated path by hand (it refuses without a cold bucket and refuses
  today or later). `--dry-run` reports the partitions that would be dropped without dropping
  them. A partition is dropped only when all of it is before `-before`, so a day in the middle of a
  monthly partition keeps the whole month. `-before` **overrides the hot-retention window** (including the 45-day default), so it
  is the cutoff to choose carefully.

## Audit export

Organisations can ship the audit trail to an OpenSearch/Elasticsearch-compatible `_bulk` endpoint
(#50). It is **off by default**: set `BALEIA_AUDIT_EXPORT_URL` to enable it. Application logs stay
on stdout and are not exported.

- **Configuration:** `BALEIA_AUDIT_EXPORT_URL`, `_INDEX` (default `baleia-audit`, monthly
  `baleia-audit-YYYY.MM`), `_AUTH` (`none`|`basic`|`bearer`|`api_key`), `_USER`/`_PASSWORD`/`_TOKEN`,
  `_BATCH` (500), `_INTERVAL` (30s), `_CA_FILE`.
- **Schedule:** the `audit-export` schedule runs `AuditExportWorkflow` every `_INTERVAL`; one pass
  loops batches until caught up (up to 5 minutes) and returns.
- **At-least-once, ordered, resumable:** the cursor (`audit_export_cursor`) stores the last
  accepted `(occurred_at, id)` and only moves forward, never past a failed item. Documents use a
  deterministic `_id` (`<occurred_at unix nanos>-<id>`), so re-sends overwrite.
- **Safety lag:** events newer than 10 s are not exported, so a concurrent transaction that
  commits an earlier `occurred_at` is not skipped.
- **`audit_events` is never modified.**
- **Index template:** install `deploy/opensearch/audit-template.json`.
- **Lag:** `baleia_audit_export_lag_seconds` is the age of the newest unexported event;
  `baleia_audit_export_events_total{outcome}` counts batches. A lag over 15 minutes for 15 minutes
  fires [BaleiaAuditExportLagging](#baleiaauditexportlagging). A local target runs under the
  compose `opensearch` profile.

## Cold offload and retention

The audit trail and the query history are offloaded to S3 and pruned after their hot windows
(ADR 0024). The OpenSearch export above is a search path; the cold sink is the durable copy that
retention is gated on.

- **Format:** gzip NDJSON, one set of objects per UTC day under
  `<prefix>/<stream>/<yyyy>/<mm>/<dd>/`, with a per-day `manifest.json` recording the stream, the
  day, and each object's key, row count and checksum. The audit stream writes
  `audit-YYYYMMDD-<hash>.ndjson.gz`; query history writes the pair
  (`query_executions-YYYYMMDD-<hash>.ndjson.gz` and `query_statements-YYYYMMDD-<hash>.ndjson.gz`),
  so a statement is never offloaded without its execution and a day is not complete until both
  exist. A very large day is split into several objects, all in the day's manifest. The cursor
  advances past a day only after its manifest is written. A day with no rows still gets a
  manifest, so its empty partition can be dropped. That is about 365 manifests per stream per
  year. The first pass of a stream starts on the 1st of the month of its oldest row, so the
  days before that row have manifests too.
- **Configuration**, per stream (`AUDIT` and `QUERY_HISTORY`):

  | Setting | Default | Meaning |
  |---|---|---|
  | `BALEIA_<STREAM>_COLD_BUCKET`, `_COLD_PREFIX` | off | The cold sink |
  | `BALEIA_COLD_S3_*` | `S3_*` | Store and credential of both cold sinks ([Storage credentials](#storage-credentials)) |
  | `BALEIA_<STREAM>_RETENTION` | `45d` | Hot window, at least `1d`; written as `45d` or `1080h` |
  | `BALEIA_<STREAM>_RETENTION_CADENCE` | `weekly` | `daily` (03:00 UTC), `weekly` (Sunday 03:00 UTC) or a five-field cron expression in UTC |
  | `BALEIA_<STREAM>_OFFLOAD_BEFORE_DROP` | `true` | `false` drops on age alone, with no cold copy (see below) |
  | `BALEIA_<STREAM>_COLD_GRACE` | `1d` | Margin past the window before a day is droppable |
  | `BALEIA_PRUNE_MAX_PARTITIONS` | `14` | Days dropped per run, per stream; a partition counts all its days, and a run drops at least one |

  A value that cannot be read (`45 days`, `0`, `FALSE`, a cron with six fields) stops the worker at
  startup instead of falling back to a default: these settings decide when data is deleted.
- **Encryption in transit:** the cold copies hold SQL text. With TLS off (`S3_USE_SSL=false`, the
  default, which `BALEIA_COLD_S3_USE_SSL` inherits) it crosses the network in clear: enable TLS for
  any store that is not on the same host.
- **Schedules:** `audit-offload` and `query-history-offload` (hourly, only with a cold bucket), and
  `audit-retention` / `query-history-retention`, on each stream's cadence. A stream's retention
  schedule exists when it has a cold bucket, or when it opted out of the gate; a stream with
  neither never drops anything, and raises [BaleiaRetentionBacklog](#baleiaretentionbacklog) once
  its oldest partition is past the allowance.
- **Fail-closed:** a partition is dropped only if the cold cursor has advanced past it and the
  manifest of every day it spans exists and validates: the manifest names that stream and day, and every object
  it lists is in the cold store with the recorded checksum and row count. A day that fails the
  check is skipped, with the reason in the worker log (`reason`), and holds its whole partition: a
  daily partition is only that day, while a monthly one (ADR 0037) also keeps the days that verify,
  and the reason names the failing day. An
  unconfigured or unreachable cold sink grows the database (with alerts) rather than losing data.
- **Opting out of the offload gate:** `BALEIA_<STREAM>_OFFLOAD_BEFORE_DROP=false` drops partitions
  past the window on age alone, for a deployment that keeps no cold copy on purpose. **It loses
  data by configuration**: with no cold bucket nothing is recoverable once dropped, and with one the
  offload still runs but a partition is dropped without checking that it finished, so a copy may
  exist and is not guaranteed. It is loud: the worker logs a warning at startup that says which of
  the two applies, and every dropped partition writes an audit event (`partition.drop`, reason
  `offload_gate_skipped`) naming the stream, the day (and the last day of a partition that spans several) and whether a cold bucket was configured. With the default (`true`) an unconfigured cold sink
  still blocks every drop.
- **Draining a backlog:** a retention run drops partitions until they add up to
  `BALEIA_PRUNE_MAX_PARTITIONS` days (14 by default). A monthly partition is more than that, so
  where history is monthly (PostgreSQL, upgraded from 0.7.0) a run drops one month by default:
  with the weekly default, three years of history catch up in about 35 weeks. With daily
  partitions and the weekly default one more week of days becomes droppable between runs, so a run
  that drops 14 days shrinks the backlog by 7 days per week: a database that holds 400 days with a
  46-day window (window plus grace) needs about 51 weeks to catch up. To go faster, raise the cap or run
  the stream on `daily`. For the **audit** stream only, `migrate -cmd=audit-prune -before=YYYY-MM-DD`
  drains it in one go, with no cap and through the same gates. That command selects `audit_events`
  alone, and it refuses to run without `BALEIA_AUDIT_COLD_BUCKET`, also when the audit stream has
  opted out of the gate. The query history has no such command: use the cap and the cadence.
  [BaleiaRetentionBacklog](#baleiaretentionbacklog) fires during the drain, because the oldest
  partition is past the allowance; that is expected.
- **Upgrading from 0.7.0:** store migration 14 converts `audit_events`, `query_executions` and
  `query_statements` to partitions, from the oldest row through today plus the horizon. They are
  daily, except on PostgreSQL, where the months before the one holding the day 46 days ago get one
  partition each, so that a long history fits the default lock table: there is no lock setting to
  raise (ADR 0037). The exception is a database that an earlier release left partly converted, with
  a long history already in daily partitions: finishing it may still need
  `max_locks_per_transaction` raised, which takes a PostgreSQL restart.
  It runs in stages (preparation, one transaction per old foreign key, one per table, then one per
  new foreign key) and checks each copy day by day (row count and a checksum over the ids) before
  it drops the old table, so a mismatch aborts that table and keeps its rows. If a run fails, the tables
  converted so far stay converted and the rest keep their rows: fix the cause, delete the dirty
  ledger row the runner names (do not just set `dirty` to false: that marks the migration as
  applied and it is skipped, leaving the schema incomplete), and run it again. A failed
  rollback (`store-migrate-down`) is the opposite: its row is still the applied migration, so
  restore the applied schema and set `dirty` to false to retry, or delete the row if you
  finished the rollback by hand.

## Storage credentials

By default one credential, `S3_ACCESS_KEY` and `S3_SECRET_KEY`, does everything, and it can
therefore touch the cold copies and the data policy bundles as well as the query results. To
separate them, give the cold copies (`BALEIA_COLD_S3_*`) and the bundles
(`BALEIA_DATA_POLICY_S3_*`) keys of their own and limit each key in your object store. Set them on
the API and the worker alike, and on wherever you run `migrate -cmd=audit-prune`, which reads the
cold manifests. Baleia does not create any of these buckets: create them first.

The least each credential needs, in AWS IAM terms:

| Credential | Objects | Object permissions | Notes |
|---|---|---|---|
| Query results (`S3_*`) | `S3_BUCKET`, `query-results/` | `s3:GetObject`, `s3:PutObject`, `s3:DeleteObject` | Without `BALEIA_DATA_POLICY_S3_*` it also needs get and put on `data-policies/bundles/` |
| Cold copies (`BALEIA_COLD_S3_*`) | the two cold buckets | `s3:GetObject`, `s3:PutObject` | No delete |
| Policy bundles (`BALEIA_DATA_POLICY_S3_*`) | the bundle bucket, `data-policies/bundles/` | `s3:GetObject`, `s3:PutObject` | No delete |

Each also needs, on its buckets:

- `s3:ListBucket`. Without it AWS answers `AccessDenied` instead of "not found" for a missing
  object, which the offload and the [bundle fallback](data-policies.md#where-the-bundles-are-stored)
  rely on; the object storage health check needs it too, and [result retention](#result-retention)
  lists `query-results/` with it.
- `s3:GetBucketLocation`, when the region setting is empty.
- `s3:AbortMultipartUpload` on the objects, so that a large upload that fails is cleaned up.

The system status page checks the results bucket and, when set, the bundle bucket.

## Result retention

Every statement that returns rows stores them under `query-results/` in `S3_BUCKET`. They are kept for `BALEIA_RESULT_RETENTION` (default `7d`). The window must be at least `1d` and at least `BALEIA_EXECUTION_TIMEOUT` plus one hour, so that a running script keeps its results; the API and the worker refuse to start otherwise.

The `result-retention` schedule runs once a day in the worker. It deletes first the data keys older than the window, which makes those results unreadable at once, and then the objects older than it, by their age in the store. That covers objects with no key: of failed uploads, and the ones stored before results were encrypted. The history of the executions is not touched.

- The worker logs `result retention: deleted expired results` with the number of keys, objects and bytes, and how many objects could not be deleted.
- A large backlog is deleted in batches. A pass that fails halfway, or leaves objects it could not delete, continues the next day; a pass with such objects fails in Temporal, and [BaleiaScheduleStale](#baleiaschedulestale) fires after three days.
- **The first pass after an upgrade deletes every result older than the window.** To keep them longer, set `BALEIA_RESULT_RETENTION` before upgrading.
- Nothing outside `query-results/` is deleted. The bucket can also hold data policy bundles and the cold copies of the audit trail and query history; the API and the worker refuse to start with a cold prefix under `query-results/` in that bucket.

The permissions the pass needs, `s3:ListBucket` and `s3:DeleteObject` among them, are in [Storage credentials](#storage-credentials).

On a **versioned bucket** a delete leaves the earlier version behind. Add a lifecycle rule that expires noncurrent versions under `query-results/`; the objects stored before results were encrypted are readable until it does. A lifecycle rule that aborts incomplete multipart uploads under the same prefix removes what an interrupted upload leaves, which no listing shows.

## Binding reconciliation

`POST /api/v1/engines/{id}/reconcile` (admins; dry run unless `?dry_run=false`) checks every
managed binding of a federated engine against what the engine reports (#37):

| Situation | Action |
|---|---|
| active or in error, missing in the engine | `create` (sync) |
| active, loaded with an older version or not confirmed by the plugin | `recreate` (sync) |
| provisioning or updating for over 5 minutes (the apply was cut off, for example by a restart) | `recreate` (sync), reason `interrupted_apply` |
| deprovisioning, still in the engine | `drop`, then disabled |
| deprovisioning, already gone | disabled |
| a name Baleia managed that no binding owns any more | `drop` |
| a catalog the engine has that Baleia does not manage | reported as `adopted`; **never dropped or changed** |

Every change goes through the binding lifecycle's guarded transitions, so a binding a user is
changing is skipped. A binding still inside its provisioning or updating window is never touched;
past it (5 minutes, or four engine call deadlines if that is longer) the reconciler marks it failed
with the code `interrupted` and applies it again, unless it was disabled or changed meanwhile. At most `BALEIA_RECONCILE_MAX_ACTIONS` (20) changes per run; the rest are
reported. Each run is kept (the last 100 per engine, `GET /api/v1/engines/{id}/reconcile-runs`), and
each applied change is audited as `catalog.reconcile`. The worker logs one dry run at boot (counts
only). A schedule (`catalog-reconcile`) runs only when `BALEIA_RECONCILE_INTERVAL` is set (at least
5 min). `POST /api/v1/trino/reconcile` is a deprecated alias for the default Trino engine.

## Metadata snapshots

The explorer, autocomplete and search read stored metadata (namespaces, tables, columns), not live
`SHOW`/`DESCRIBE` calls. A pass of a catalog (`MetadataSyncWorkflow`, workflow id
`metadata-sync-<catalog id>`) stores what the catalog's source reports:

- **Iceberg catalog managers** (Polaris, Nessie, Iceberg REST): namespaces recursively, then each
  table. The fingerprint is the table's `metadata-location`; Polaris answers an unchanged table
  with `304` to the stored ETag, so a pass over an unchanged catalog loads no table.
- **Databases** (PostgreSQL, MySQL/MariaDB, SQL Server, Oracle, SQLite, ClickHouse): one query per
  catalog for every table and column. The fingerprint is an md5 of the columns.
- **Through an engine** (catalogs adopted from Trino, Flight SQL, kinds Baleia cannot read
  directly): the dialect's one-query catalog listing, in a read-only session as the engine's
  service identity, through the catalog's first active binding.

Every enabled catalog is refreshed every `BALEIA_METADATA_SYNC_INTERVAL` (default 15 min, at least
5 min) by the `metadata-sync` schedule, and right after it is created or changed (a new direct
engine's native catalogs too). Each scheduled pass first refreshes every enabled engine's catalogs:
new databases of a direct engine become native catalogs (missing ones are disabled, never deleted)
and catalogs found in Trino are adopted. At most 4 catalogs sync at once.

Tables a pass does not see are tombstoned (`removed_at`) and purged after 7 days. One pass per
catalog runs at a time (an advisory lock, and the workflow id). `GET
/catalogs/{id}/metadata/sync-runs` lists the latest passes with an `error_code` when one failed;
the source's own message is in `metadata_sync_runs.error_message` and the worker's log. A pass left
`running` by a crashed worker is failed with `interrupted` by the next pass of the catalog.

## Registering a connection

`POST /api/v1/catalog-connections` registers a data source with everything its access mode
creates, in one request ([ADR 0029](adr/0029-connection-access-modes-determine-engine-and-catalog-lifecycle.md)).
`access_mode` is `direct` or `federated`; a type that declares both needs an explicit choice, one
that declares a single mode gets it, and the mode cannot change afterwards.

| Mode | The request also carries | One transaction writes | After the commit |
|---|---|---|---|
| `direct` | nothing | the connection, its native engine (named after the connection), the native catalogs and their bindings | the metadata sync starts |
| `federated` | `engine_ids` (at least one) and `catalog_registration` (the catalogs, as in `POST /connections/{id}/catalogs`) | the connection, the logical catalogs, their bindings on every selected engine and any `share_with_workspace_id` grants | each engine applies its catalogs through the binding lifecycle |

A direct registration pings the source and discovers its catalogs before the transaction opens, so
an unreachable source answers `422 engine_unreachable` and writes nothing. Any failure inside the
transaction leaves no connection, engine, catalog or binding. A taken connection or engine name is a
`409`.

The 201 body is the connection with its `catalogs` and, for `direct`, its `engine`. A federated
registration commits the desired state first, so a `201` does not say the engines have applied it:
each catalog's `sync_status` is `synced` once its engine confirmed it, `pending` while it is being
applied, and `error` when the engine refused it. An `error` is not rolled back; the desired state
stays and the reconciler repairs it (see [Binding reconciliation](#binding-reconciliation)).

### Registering a Polaris catalog once

A Polaris catalog is registered in Baleia once, with or without
[data policies](data-policies.md). Two catalogs of Polaris connections are the same one when they
have the same warehouse, on the same connection or on connections with the same address and realm.
A connection without a realm is in `POLARIS`, and a catalog without a warehouse is on its
connection's. Letter case and a trailing slash in the address are ignored, as is the letter case of
the warehouse; the realm is compared as written. Baleia compares addresses, not servers, so give each
server one address.

Creating or enabling a catalog, changing its warehouse, and changing a connection's address, realm
or warehouse answer `409 catalog_already_registered` when they would register one twice, with the
name it is registered under in `params.catalog`. A removed catalog can be registered again, unless
it still has published data policies.

Catalogs registered twice before this rule keep working and can be edited, disabled and removed.
Once one of the two is disabled, it cannot be enabled while the other one is.

## Registering a federated engine

`POST /api/v1/engines` registers a query engine on its own, before any data source exists
([ADR 0029](adr/0029-connection-access-modes-determine-engine-and-catalog-lifecycle.md)). The
**Register engine** button on the Engines page sends this one request. The body is the engine's
`name` (lowercase letters, digits, `-` and `_`) and a `connection` holding the engine kind's
`type`, `config` and `credentials`; the kinds on offer come from the provider registry (Trino, and SQE
where it is enabled).

The endpoint is pinged with `SELECT 1` through the connection dialer before the transaction opens,
so an unreachable or refused endpoint answers `422 engine_unreachable` and writes nothing. One
transaction then writes the engine-family connection and the federated engine, so a failure leaves
neither. The `201` body is the engine, which starts with no bindings; its catalogs arrive when a
federated data source names it in `engine_ids` (see above).

| Status | Cause |
|---|---|
| `403` | the caller may not create connections (admins only unless `BALEIA_CONNECTIONS_CREATE=everyone`) |
| `409` | the engine or connection name is taken (the connection takes the engine's name) |
| `422` | invalid name or settings; a `type` that is not a federated engine kind (`engine_unsupported`); `engine_ids` or `catalog_registration` in the body; an unreachable endpoint (`engine_unreachable`) |

SQE is experimental and offered only with `BALEIA_SQE_ENABLED=true`; [SQE](sqe.md) has its settings. Its
body also names `catalog_connection_id`, the Polaris connection whose catalogs it uses; every other type
refuses the field. A missing, unusable or non-Polaris connection is a `422`, and that connection cannot be
deleted (`409 connection_in_use`) while the engine uses it.

To check an engine after registering it, open its page as a user signed in through the identity provider:
**Test** only checks that the server answers, and the readiness line says whether SQE can be used. The
**Catalogs** tab says which catalogs SQE lacks, and takes one off the engine or puts it back
([Catalogs on the engine](sqe.md#catalogs-on-the-engine)).

A Trino that needs HTTPS and a login takes `username` and `password`, and a private or self-signed
certificate needs its PEM bundle in `ca_cert`. There is no option to skip certificate verification.
`BALEIA_TRINO_CA_FILE` trusts the CA of the bundled Trino only, not of the engines registered here.

### Direct connections left without an engine

Before a direct connection created its engine in the same transaction, the two were separate
requests, and a failure between them could leave a `direct` connection with no engine. On start the
API repairs each one: it opens the stored credentials, pings the source and discovers its catalogs,
then one transaction creates the engine (named after the connection), its native catalogs and their
bindings. A lock on the connection and a recheck inside the transaction keep concurrent starts from
creating a second engine, and the repair never deletes a connection. A connection that cannot be
repaired (unreachable, credentials that no longer open) is logged at error level as
`incomplete direct connection reconciliation failed`, with its id and name, and tried again at the
next start. The log is the only record of the failure.

An older binary can still write the access mode `trino` during a rolling upgrade. The database check
keeps accepting it and the API reports such a row as `federated`; nothing rewrites it afterwards, so
it stays `trino` in the table.

## Connection tests

`POST /api/v1/catalog-connections/test` checks connection settings before they are saved and
persists nothing (#12); `POST /api/v1/catalog-connections/{id}/test` runs the same checks on a
saved connection. The UI only enables *Create* after a test of the exact settings succeeded.
The checks are the connection's roles, or the `intents` asked for:

| Check | What it proves |
|---|---|
| `ping`, `list_catalogs` | Baleia can reach and read the source (`metadata`) |
| `direct_engine` | Baleia can run SQL on it, through a transient engine that is never registered |
| `bind:<engine>` | a federated engine can reach it, through a short-lived catalog `baleia_test_*` |

A failed check carries a bounded `error_code` (`unreachable`, `tls`, `auth_failed`, `forbidden`,
`not_found`, `timeout`, `provider_unsupported`, `connection_denied_network`, `engine_unavailable`,
`internal`) and a short `error_message`; the upstream body is only logged. Each user may run 10
tests a minute (`429` beyond). A test catalog is dropped as soon as its check ends; one left by a
crash expires after 2 min and is dropped by the `ephemeral-catalog-sweeper` schedule (every
minute).

## Workload tagging (Trino)

Baleia tags every Trino session with the run's workload class (#399, ADR 0014):
the client tag `baleia.class=<class>` and, when the session may write, the
`query_priority` session property. The classes are `interactive`, `heavy` and
`background`. Trino treats **larger numbers as higher priority**
(`trino-main` `SystemSessionProperties`), so Baleia sends `interactive=10`,
`heavy=5`, `background=1`.

The Baleia catalog guard denies every system session property except
`query_max_*` in a read-only session, so a read-only run carries the client tag
but not `query_priority`; a resource-group selector on `baleia.class` is the
reliable path until the guard allows `query_priority`.

The tag is sent whether or not [workload management](guides/workload.md) is
on. Without Baleia's own queues, or alongside them, a Trino resource-group
policy keyed on the client tag splits the classes inside Trino too:

```properties
resource-groups.configuration-manager=file
resource-groups.config-file=etc/resource-groups.json
```

```json
{
  "rootGroups": [
    {
      "name": "baleia",
      "softMemoryLimit": "80%",
      "hardConcurrencyLimit": 50,
      "maxQueued": 500,
      "subGroups": [
        { "name": "interactive", "hardConcurrencyLimit": 20, "maxQueued": 200 },
        { "name": "heavy", "hardConcurrencyLimit": 3, "maxQueued": 20 },
        { "name": "background", "hardConcurrencyLimit": 2, "maxQueued": 20 }
      ]
    }
  ],
  "selectors": [
    { "clientTags": ["baleia.class=interactive"], "group": "baleia.interactive" },
    { "clientTags": ["baleia.class=heavy"], "group": "baleia.heavy" },
    { "clientTags": ["baleia.class=background"], "group": "baleia.background" },
    { "group": "baleia.interactive" }
  ]
}
```

Selectors are evaluated in order and the first match wins; the last one is the
catch-all for a session with no class. Set the root group's `schedulingPolicy`
to `weighted` or `query_priority` to also honour the session property.

### Managed Trino resource groups (A-5)

Baleia can also generate this document itself and publish it into Trino's
**database** resource group manager, so the capacities an admin sets in
Settings › Workload become Trino's own queue (A-5, #598–#601). This is the
per-engine handover that avoids double queueing: when it is on, Baleia stops
holding Trino runs in its own admission queue and lets Trino's resource group
queue them instead.

To hand a Trino engine over:

0. Before you start, make sure Trino already limits Baleia's sessions, e.g.
   the file-based policy above. From step 1 until step 2 takes effect, Baleia
   no longer queues the engine's runs while Trino still uses its previous
   manager; if that manager has no limits, the runs reach the cluster
   unthrottled. Without such a policy, do the two steps in a quiet window.
1. Turn the engine's switch on: the `trino_resource_groups_enabled` field of
   its queues (`PUT /engines/{id}/queues`, or Settings › Workload). Saving
   publishes the groups in the same transaction as the switch and the
   capacities; if publishing fails, nothing changes and the save reports the
   error.
2. Point Trino's resource group manager at the same Postgres (the file
   `deploy/trino/resource-groups.properties` ships this). Do it after step 1:
   a `db` manager reading empty tables has no group to put a query in.

```properties
resource-groups.configuration-manager=db
resource-groups.config-db-url=jdbc:postgresql://postgres:5432/baleia
resource-groups.config-db-user=baleia_trino
resource-groups.config-db-password=${ENV:BALEIA_TRINO_DB_PASSWORD}
```

Each class gets a group under `baleia` and a selector on its `baleia.class`
tag. A closed class (max running 0) keeps its group with
`hardConcurrencyLimit` 0, so Trino holds its runs (up to its max queued) as
Baleia's own queue would, instead of routing them into an open class. Sessions
without the tag fall back to `interactive`, or to the first open class.

Baleia writes the generated `resource-groups.json` into the `resource_groups`
and `selectors` tables, and records each write as a revision in
`trino_resource_group_revisions`. Every save of the engine's queues while the
switch is on publishes a new revision. **Trino reloads those tables every
second**, so a capacity change applies without a coordinator restart.

The groups are written under `BALEIA_TRINO_RESOURCE_GROUPS_ENVIRONMENT`
(default `production`), which must match the cluster's `node.environment`. The
tables hold one set of groups per environment, so only one engine can own them
at a time: turning the switch on for a second engine is refused until the
first one's is off. Only a Trino engine has the switch.

Turning the switch off restores Baleia's own admission queue as the authority,
with no restart. Baleia leaves the tables as they are and publishes nothing
while the switch is off, so a capacity saved afterwards does not reach Trino:
as long as Trino's `db` manager still reads the tables, it applies the last
limits published while the switch was on, to Baleia's runs and to any other
session. To hand admission back for good, point Trino at its previous manager
(or remove the `db` manager) after turning the switch off.

**Rollback.** To undo a capacity or ceiling change, save the previous values
again: that publishes them as a new revision. `trino_resource_group_revisions`
keeps every written document, so the earlier values can be read from there.

### Direct engines

Where a direct engine has a native workload mechanism, Baleia sends the class
there too (#552):

| Engine | What Baleia sends | Where to see it |
|---|---|---|
| PostgreSQL | `application_name = baleia:<source>:class=<class>:<execution_id>` (truncated to 63 bytes) | `pg_stat_activity.application_name` |
| ClickHouse | the `priority` setting: `interactive=1`, `heavy=5`, `background=10` | `system.query_log` / `system.processes` |
| SQL Server | `Application Name=baleia-<class>` on the session's connection | Resource Governor classifier on `PROGRAM_NAME()` |
| Oracle | `DBMS_APPLICATION_INFO.SET_MODULE('baleia-<class>', <source>)` | `v$session.module` / Resource Manager consumer groups |
| MySQL/MariaDB, SQLite, Flight SQL | nothing native; Baleia's own queue is the control | — |

## Adaptive admission (Trino)

With `BALEIA_WORKLOAD_ENABLED=true`, the Lens cluster poller can throttle an
engine's admission queue (#551, #579). While the latest `cluster_snapshots`
row is above a threshold, only `interactive` runs are admitted and
`heavy`/`background` wait for the gate to lift. The gate is a signal to the
admission workflow, so it is reversible without a restart and clears on the
next snapshot below the threshold.

| Setting | Default | Trigger |
|---|---|---|
| `BALEIA_WORKLOAD_ADAPTIVE_QUEUED_THRESHOLD` | 20 | `queued_queries` above it |
| `BALEIA_WORKLOAD_ADAPTIVE_BLOCKED_THRESHOLD` | 10 | `blocked_queries` above it |
| `BALEIA_WORKLOAD_ADAPTIVE_MEMORY_HEADROOM_PCT` | 10 | free/total memory below it |

`0` disables a trigger. The queued-query gate is the primary one; the blocked
and memory gates catch saturation that the queue length does not show.

## BI gateway capacity

The BI gateway (ADR 0017) runs inside the API pods (`BALEIA_BI_GATEWAY_ADDR`,
rendered from `biGateway.enabled` in the chart), so **`api.replicas` is the
BI gateway's scale too**: every BI statement and every `nextUri` follow is an
HTTP request served by an API pod. The gateway keeps no per-query state, and a
rewritten URI carries a signature any replica can verify with the shared
`BALEIA_BI_GATEWAY_SECRET`, so scale out without session affinity.

- **Concurrency.** Each BI tool holds one statement in flight per open
  query/tab, plus short follow requests for its pages. Size `api.replicas` for
  the BI users you expect on top of the editor and API traffic, and keep the
  total (replicas × limit) inside what the coordinator and its resource groups
  can run. The gateway's own knobs are
  `BALEIA_BI_MAX_CONCURRENT_PER_KEY` (default 5) and
  `BALEIA_BI_MAX_CONCURRENT_PER_WORKSPACE` (default 20); over them the BI tool
  gets HTTP 429 with `Retry-After`. They bound a single key or workspace, not
  the cluster: the coordinator's queues still apply through the `baleia`/`bi`
  client tags.
- **Memory.** The gateway stores nothing and streams page by page: it holds at
  most one Trino page per in-flight request while it rewrites the URIs. Trino
  484 caps a page at 1 MiB (`TARGET_RESULT_SIZE`, fixed server-side, not
  requestable by a client), so a pod's added memory is roughly *in-flight BI
  requests × 1 MiB* plus the request/response copies. Results never go through
  Temporal or object storage.
- **Connections.** Each running BI statement keeps one HTTP connection from
  the gateway to the coordinator for its duration; the Trino `NetworkPolicy`
  and the connection pools see it like any other Baleia statement. Trino's
  query limits, resource groups and `BALEIA_STATEMENT_TIMEOUT` still apply.
- **Visibility.** Every BI statement is an execution with origin `bi` in the
  history (and in audit), so the usual history and monitoring views cover it;
  the per-key and per-workspace running counts come from the same table.
- **Readiness.** `GET /admin/bi-gateway` (admins) reports whether the listener,
  the HMAC secret and the public URL are configured, whether the global switch is
  on, and the health and concurrency state. `GET /workspaces/{id}/bi-status`
  (workspace members) adds the workspace switch, the available Trino targets and
  the caller's key permissions. Both return stable `blocked_by` codes, so a
  broken path is diagnosed without a BI tool.
- **Revocation.** Turning the gateway off globally (admin, `PUT
  /admin/bi-gateway`), turning BI off for a workspace (`bi_enabled`), or
  revoking the key takes effect at the next request on any replica.

### OpenMetadata through the BI gateway

OpenMetadata discovers Baleia through two connectors that share the workspace
BI key, and Baleia never calls OpenMetadata:

- OpenMetadata's stock **Trino** connector ingests the physical metadata:
  catalogs, schemas, tables, columns and views.
- The [`baleia-openmetadata`](https://github.com/maltzsama/baleia-openmetadata)
  connector ingests the semantic catalog: semantic models as data models and
  metrics as metrics, with lineage to the tables the Trino connector ingested.
  It reads the [semantic catalog routes](#semantic-catalog-routes) of the
  gateway.

Configure one OpenMetadata database service per Baleia workspace, with the
service's catalog and schema set to the physical scope the workspace is allowed
to discover. Saved queries are workbench content and are not exposed to
OpenMetadata.

The service host must be the gateway's public TLS origin, including its port
but not a `/v1` path. Use the workspace BI key as the Trino password and the
key owner's e-mail as the Trino user. A production deployment must terminate
TLS before the gateway or at the gateway's ingress; the key is a password
credential and must not travel over plaintext HTTP. OpenMetadata owns the
ingestion schedule and stores the metadata it discovers.

The minimum Baleia-side privileges are:

- the global BI gateway is enabled and healthy;
- BI is enabled on the target workspace;
- the workspace has a Trino target; and
- the workspace is granted only the catalogs the service should discover.

The gateway remains read-only for this integration. Catalog grants, workspace
disablement and BI-key revocation are enforced on every request, including
metadata polling and `nextUri` follows. Revoke the key or turn BI off for the
workspace to make the integration fail closed; no OpenMetadata-side cleanup is
required to stop access.

Metadata introspection is recorded in query history and audit with
`origin=bi`, like every other statement arriving through the BI gateway. This
keeps monitoring, limits and retention consistent, but means a metadata scan
can add visible read activity. The gateway logs and metrics expose request
status, latency and the existing BI concurrency state; credentials are never
logged. The BI key is returned only once by the authenticated key-creation
response, while later Baleia API responses never return it and OpenMetadata
tokens are never handled by Baleia.

#### Semantic catalog routes

The gateway listener serves the key's workspace semantic catalog, read-only
([ADR 0030](adr/0030-semantic-catalog-through-the-bi-gateway.md)). The routes
authenticate like a statement (HTTP Basic with the key owner's e-mail and the
BI key) and honor the global and workspace BI switches:

| Route | Response |
|---|---|
| `GET /baleia/v1/semantic` | `contract_version`, `workspace`, `models` and `metrics` counts |
| `GET /baleia/v1/semantic/models?after=&limit=` | `items` (semantic models) and `next_after` |
| `GET /baleia/v1/semantic/metrics?after=&limit=` | `items` (standalone metrics) and `next_after` |

`limit` defaults to 100 and accepts 1 to 500; pass the previous page's
`next_after` as `after` until it is absent. A model carries its columns (the
visible dimensions with their logical types), its metrics with the SQL Baleia
compiles for each, its source and `source_tables`. A metric carries its
rendered SQL and `source_tables`. Source tables are named
`catalog.schema.table` as the key's engine names them, which is how the Trino
connector names them through the gateway, and only granted tables on that
engine are listed. Content visible to the key owner is returned; content in
spaces the owner cannot read is not. Each read is audited as
`bi_gateway.semantic_read`; reads are not statements and do not appear in query
history. `contract_version` changes only on an incompatible change.

```sh
curl -u "owner@example.com:$BI_KEY" "https://bi.example.com/baleia/v1/semantic/models?limit=100"
```

The tested compatibility matrix is Trino `484`, OpenMetadata `2.0.9` and
`2.1.0` with their matching ingestion images, and the pinned Baleia gateway in
the repository revision under test. The reproducible harness is `make e2e-openmetadata`,
which is deliberately separate from `make e2e`: it starts the heavyweight
OpenMetadata quickstart and is intended for manual runs or a dedicated nightly
job (`openmetadata-e2e`), not ordinary pull-request CI. The harness asserts
physical tables and their columns through OpenMetadata, that the semantic
catalog routes name exactly the tables OpenMetadata ingested, and that the
released `baleia-openmetadata` connector creates the data models, metrics and
lineage and soft-deletes a model removed from Baleia. View ingestion is enabled, and a view is
asserted when `OPENMETADATA_VIEW_NAME` is set against a source connector that
exposes a supported view definition; connectors without view definitions cannot
provide view lineage through the Trino protocol.

## Runbooks

### BaleiaAPIDown

Prometheus has not scraped an API pod for 2 minutes.

1. Check the pod: `kubectl get pods -l app.kubernetes.io/component=api`. Then run `kubectl describe pod` and `kubectl logs --previous` on it.
2. If the pod is in a crash loop, read the last log lines:
   - `temporal at <host> unreachable for 30s` means Temporal stayed unreachable at boot;
   - other startup failures show the database or migration error.
3. If the pod is running but the target is down, the scrape cannot reach it. Possible causes:
   - a network policy;
   - a wrong `prometheus.io/port`;
   - `BALEIA_METRICS_ENABLED=false`;
   - a token mismatch, which shows as 401 in the target's last error.

### BaleiaWorkerDown

Prometheus has not scraped a worker pod for 2 minutes. While no worker runs, nothing on the task queue moves:
- query executions;
- the schedules;
- catalog jobs.

The worker's own gauges (`baleia_schedule_*`) vanish with it, so this alert, not [BaleiaScheduleStale](#baleiaschedulestale), is the one that fires.

1. Check the pod: `kubectl get pods -l app.kubernetes.io/component=worker`. Then run `kubectl describe pod` and `kubectl logs --previous` on it.
2. If the pod is in a crash loop, read the last log lines. `temporal at <host> unreachable` means Temporal is down. Database errors mean Postgres.
3. If the pod is running but the target is down, the scrape cannot reach `:9090`. Check the following:
   - `BALEIA_WORKER_METRICS_ADDR`;
   - the `metrics` port;
   - the token.

### Interrupted executions

All statements of an execution run in one worker activity holding one engine session. If the
worker dies mid-statement (crash, eviction, `kubectl delete pod`), Temporal notices the missing
heartbeat within 30 s and the workflow:
- marks the running statement `failed` with `error_code = interrupted`;
- asks the engine to stop that statement by its persisted handle (best effort);
- marks the remaining statements `skipped` and the execution `failed`.

The interrupted statement is not run again: its outcome on the engine is unknown (an `INSERT` may
have committed). `BALEIA_STATEMENT_TIMEOUT` bounds each statement; `BALEIA_EXECUTION_TIMEOUT`
(default `2h`) bounds the whole script.

### BaleiaHighErrorRate

More than 5% of API requests returned 5xx over 10 minutes.

1. Find the routes: `sum by (route) (rate(baleia_http_requests_total{status_class="5xx"}[10m]))`.
2. Read the API logs for those routes. Each line carries `request_id`, which the response's `X-Request-ID` header also returns.
3. Common causes:
   - the database is unreachable or the pool is saturated (see [BaleiaDBPoolSaturated](#baleiadbpoolsaturated));
   - Temporal is down, which fails execution routes;
   - the object store is failing (`baleia_storage_operations_total{outcome="error"}`).

### BaleiaSlowAPI

The p95 latency of a route has been above 2 s for 15 minutes. Result downloads and the execution stream are excluded.

1. Check `baleia_db_pool_acquire_duration_seconds`. Slow acquires mean the pool is too small for the load. Raise `BALEIA_DB_MAX_CONNS`, within Postgres's `max_connections`.
2. Routes that call an engine are bound by the engine:
   - catalog browsing;
   - connection tests;
   - binding create and sync.
   Check the engine's own health.
3. Check the database for slow queries (`pg_stat_statements`).

### BaleiaEngineUnavailable

Statements on an engine kind have failed with `engine_unavailable` for 5 minutes. Baleia already retried each one with backoff before it accepted a statement, so the engine itself cannot be reached.

1. `GET /api/v1/engines` lists the engines of that kind. Test their connection with `POST /api/v1/catalog-connections/{id}/test`.
2. Check the engine. For the bundled Trino, check the `baleia-trino` pod and its logs.
3. If the engine is up, the worker cannot reach it. Possible causes:
   - DNS;
   - a network policy;
   - the SSRF-safe dialer refusing a private address that the deployment did not allow.

### BaleiaScheduleStale

A recurring job has not succeeded in three of its intervals:

| Schedule | Interval |
|---|---|
| `lens-query-poller` | 30 s, or the interval set in **Settings → Monitoring** |
| `lens-cluster-poller` | 30 s, or the interval set in **Settings → Monitoring** |
| `retriever-scheduler` | 60 s |
| `lens-table-health` | 1 h |
| `metadata-sync` | `BALEIA_METADATA_SYNC_INTERVAL` (15 min) |
| `audit-partitions` | 24 h |
| `result-retention` | 24 h |

1. Check that a worker is running and polling. A worker that is down raises [BaleiaWorkerDown](#baleiaworkerdown). If `temporal_worker_task_slots_available` is flat or `temporal_*` is missing, no worker is polling.
2. In the Temporal UI, open the schedule (its ID is the alert's `schedule` label). Read the last runs' failures.
3. The gauge is set when a pass completes: for table health, retriever dispatch and metadata sync, after the whole pass, not its first activity. It restarts empty with the worker. Right after a worker restart, a schedule shows up once its next pass succeeds.

### BaleiaRetentionBacklog

The oldest partition of a stream (`audit` or `query_history`) is older than retention allows: the retention window, the grace, the cadence of the retention schedule and one day. The worker exports the start of the last day of that partition (`baleia_retention_oldest_partition_start_timestamp_seconds{stream}`) and the allowance (`baleia_retention_allowed_age_seconds{stream}`) and the alert compares them. A stream with no cold bucket and no opt-out never drops anything, and it raises this alert too, once its oldest partition is past the allowance.

1. **Expected after an upgrade.** A database that already held more history than its window has a backlog, and a run drops about `BALEIA_PRUNE_MAX_PARTITIONS` days, or one month where history is monthly. The alert stays until the backlog is gone: see **Draining a backlog** under [Cold offload and retention](#cold-offload-and-retention), or, for the audit stream only, drain it at once with `migrate -cmd=audit-prune` (it needs `BALEIA_AUDIT_COLD_BUCKET` even when the stream opted out of the gate, and it does not touch the query history, which is drained with the cap and the cadence).
2. In the Temporal UI, open the stream's retention schedule (`audit-retention` or `query-history-retention`) and read the last runs. A run that failed delays the drop by a whole cadence.
3. Read the worker log for `partition skipped` lines. Each carries the day and the reason:
   - `cursor not advanced` or a failed offload: the offload has not reached that day. A failed offload stalls at one day, so no later day can be dropped either. Fix the offload first (the cold bucket, its credentials, its reachability).
   - `manifest missing` or a manifest that fails its check: the day's objects are not all in the cold store with the recorded checksum and row count. That day holds its whole partition: a daily partition is only that day, while a monthly one (ADR 0037) also keeps the days that verify, and the reason names the failing day.
4. The stream has no cold bucket and no opt-out: set `BALEIA_AUDIT_COLD_BUCKET` (or `BALEIA_QUERY_HISTORY_COLD_BUCKET`), or set `BALEIA_*_OFFLOAD_BEFORE_DROP=false` if no cold copy is wanted on purpose.
5. The partition schedule is not running (`audit-partitions`): see [BaleiaScheduleStale](#baleiaschedulestale).

### BaleiaMetadataStale

The stalest enabled catalog has not finished a metadata pass for more than an hour (`baleia_metadata_staleness_seconds_max`; a catalog that never synced counts from its creation).

1. Find the catalog: `GET /api/v1/connections/{id}/catalogs` shows `metadata_sync_status`, `metadata_synced_at` and `metadata_sync_error_code`, and `GET /api/v1/catalogs/{id}/metadata/sync-runs` its latest passes.
2. If the `metadata-sync` schedule itself is not running, see [BaleiaScheduleStale](#baleiaschedulestale).
3. Test the catalog's connection with `POST /api/v1/catalog-connections/{id}/test`. For an `engine` source path, check its engine (see [BaleiaEngineUnavailable](#baleiaengineunavailable)).
4. Retry one catalog with `POST /api/v1/catalogs/{id}/metadata/sync`.

### BaleiaAuditWriteFailures

Audit events could not be written in the last 10 minutes, so the trail has gaps.

1. Read the API and worker logs for `error_code=audit_write_failed`.
2. If the error names a missing partition (`no partition of relation "audit_events" found for
   row`), the `audit-partitions` schedule is not running. Check
   [BaleiaScheduleStale](#baleiaschedulestale), then run it once by hand
   (`temporal schedule trigger --schedule-id audit-partitions`).
3. If the database is slow or down, see [BaleiaDBPoolSaturated](#baleiadbpoolsaturated).

### BaleiaCatalogsInError

Managed catalog bindings have been in the `error` lifecycle state for 30 minutes.

1. `GET /api/v1/catalogs/{id}/bindings` shows each binding's `lifecycle_state`, `sync_status`, `last_error_code` and `last_error_message`.
2. Fix the cause, then sync the binding. Common causes:
   - the engine refused the DDL (the plugin is not loaded, or the properties are invalid);
   - the engine was unreachable when Baleia sent the DDL.
3. `baleia_catalog_ddl_total{outcome="error"}` shows whether the engine is still refusing DDL.

### BaleiaDBPoolSaturated

More than 90% of a process's database pool has been in use for 10 minutes. Requests and activities are now queuing for connections.

1. Compare the pool size (`baleia_db_pool_max_conns`) with the load. Raise `BALEIA_DB_MAX_CONNS` for that process (default: API 20, worker 10). Keep the total across replicas under Postgres's `max_connections`.
2. If usage stays high without load, connections may be held by long transactions. Look for `idle in transaction` sessions in `pg_stat_activity`.

### BaleiaAuditExportLagging

The newest unexported audit event is more than 15 minutes old for 15 minutes.

1. `baleia_audit_export_lag_seconds` is `now - occurred_at` at the cursor. Check the worker log for
   `audit export` errors and the OpenSearch endpoint's health.
2. A failing `_bulk` (auth, mapping, TLS) leaves the cursor in place: nothing is lost, it just waits.
   Fix the sink; the next pass resumes from the cursor.
3. A partial failure advances only to the last contiguous success. The failed item's index and
   reason are logged (never the document body).
4. Confirm the cursor moved: `SELECT * FROM audit_export_cursor WHERE sink = 'opensearch';`.

### BaleiaInteractiveQueueSlow

The p95 interactive queue wait has been above 30 seconds for 10 minutes (#399).
Interactive work — editor runs, table previews, Explore — is being starved by heavy or background
work on that engine.

1. Open Settings › Workload and check the engine's capacities and the live queue depth per class.
2. Raise the `interactive` capacity (or lower `heavy`/`background`), or add a rule that routes the
   heavy work away from the engine.
3. On Trino, confirm the class reaches the engine: `baleia.class` client tags and the resource-group
   policy in `docs/operations.md#workload-tagging-trino`.

### BaleiaQueueTimeouts

Runs timed out waiting in the queue over the last 15 minutes.

1. `sum by (engine, class) (increase(baleia_execution_queue_timeouts_total[15m]))` names the engine and
   class. Raise that class's `max_running`/`max_queued`, or its queue timeout, in Settings › Workload.
2. If the engine is slow (not just busy), check its own health: `baleia_engine_*` and the Lens
   cluster view. A slow engine makes every slot long-lived, so the queue backs up.
