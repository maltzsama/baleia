---
description: "Configure the Baleia API and worker with environment variables: defaults for local development with Docker Compose and the Helm chart settings for Kubernetes."
---

# Configuration

Baleia (the API and the worker) is configured with environment variables. The defaults work for local development with the provided `docker-compose.yaml`. In Kubernetes, the Helm chart sets them from `config` and its Secret (`deploy/helm/baleia/values.yaml`).

| Variable | Default | Description |
|---|---|---|
| `PORT` | `8080` | HTTP listen port |
| `DATABASE_URL` | `postgresql://baleia:baleia@localhost:5432/baleia?sslmode=disable` | Connection string of Baleia's own store. The DSN selects the GORM dialector: a `postgres://` URL for PostgreSQL, or the MySQL go-sql-driver DSN (`user:pass@tcp(host:port)/db`) for MySQL/MariaDB |
| `JWT_SECRET` | `change-me-in-production` | Key for signing JWTs |
| `BALEIA_ENCRYPTION_KEY` | _(unset)_ | **Required.** Key that encrypts stored connection credentials and query results (≥ 32 characters, must differ from `JWT_SECRET`; generate one with `openssl rand -hex 32`). The API and the worker refuse to start without it, and both need the same value. Derived with HKDF-SHA256; each value is bound to its connection row |
| `BALEIA_ENCRYPTION_KEY_PREVIOUS` | _(unset)_ | Previous encryption key, set only during rotation: values are read with the current or previous key and always written with the current one |
| `BALEIA_ACCESS_TOKEN_TTL` | `15m` | Lifetime of an access token |
| `BALEIA_REFRESH_TOKEN_TTL` | `720h` (30 days) | Lifetime of a refresh token; a password change or reset, a role change, a suspension or a removal revokes them earlier |
| `BALEIA_RESET_TOKEN_TTL` | `30m` | Lifetime of a password-reset link |
| `BALEIA_BCRYPT_COST` | `12` | Password hashing cost, between 10 and 31; higher is slower to sign in and to brute-force |
| `BALEIA_ALLOW_AMBIENT_AWS_CREDENTIALS` | `false` | Lets an AWS Glue connection with no keys or role of its own use the host's default AWS credential chain. Off by default: otherwise any connection owner could use the platform's IAM role |
| `BALEIA_GLUE_ALLOW_INSECURE_ENDPOINT` | `false` | Lets an AWS Glue connection use an `http://` endpoint override (a local emulator such as moto). An external AWS Glue catalog is always `https` and never needs this |
| `BALEIA_AUDIT_EXPORT_URL`, `BALEIA_AUDIT_EXPORT_INDEX`, `BALEIA_AUDIT_EXPORT_AUTH`, `BALEIA_AUDIT_EXPORT_USER`, `BALEIA_AUDIT_EXPORT_PASSWORD`, `BALEIA_AUDIT_EXPORT_TOKEN`, `BALEIA_AUDIT_EXPORT_BATCH`, `BALEIA_AUDIT_EXPORT_INTERVAL`, `BALEIA_AUDIT_EXPORT_CA_FILE` | export off | Shipping the audit trail to OpenSearch/Elasticsearch: defaults, authentication modes and behavior in [Audit export](operations.md#audit-export) |
| `BALEIA_AUDIT_RETENTION`, `BALEIA_QUERY_HISTORY_RETENTION`, `BALEIA_AUDIT_RETENTION_CADENCE`, `BALEIA_QUERY_HISTORY_RETENTION_CADENCE`, `BALEIA_AUDIT_OFFLOAD_BEFORE_DROP`, `BALEIA_QUERY_HISTORY_OFFLOAD_BEFORE_DROP`, `BALEIA_AUDIT_COLD_BUCKET`/`_PREFIX`, `BALEIA_QUERY_HISTORY_COLD_BUCKET`/`_PREFIX`, `BALEIA_AUDIT_COLD_GRACE`, `BALEIA_QUERY_HISTORY_COLD_GRACE`, `BALEIA_PRUNE_MAX_PARTITIONS` | cold off; retention 45d, weekly cadence, offload before drop `true`, grace 1d, cap 14 days | Cold offload to S3 and gated retention of the audit trail and query history in [Cold offload and retention](operations.md#cold-offload-and-retention) |
| `BALEIA_RESULT_RETENTION` | `7d` | How long stored query results are kept, in days (`30d`) or a Go duration (`36h`). At least `1d` and at least `BALEIA_EXECUTION_TIMEOUT` plus `1h`; anything else stops the API and the worker. See [Result retention](operations.md#result-retention) |
| `BALEIA_PARTITION_DAYS_AHEAD` | `14` | Days past today that the `audit-partitions` schedule keeps provisioned, so it can miss that many days before a write finds no partition (at least `1`) |
| `TEMPORAL_HOST` | `localhost:7233` | Temporal server address |
| `BALEIA_TEMPORAL_UI_URL` | — | Temporal UI base URL; when set, a maintenance run links to its workflow there |
| `BALEIA_TEMPORAL_NAMESPACE` | `default` | Temporal namespace the worker's workflows live in (used in the UI link) |
| `TRINO_URL` | `http://localhost:8088` | Trino coordinator REST endpoint. Set but empty, it means no Trino (see [Choose the engine setup](install.md#choose-the-engine-setup)); not set at all, it keeps the local development default. At API boot it also seeds the default Trino engine (with the service and admin identities below) and keeps it in step while that engine's connection has no owner (`created_by` is NULL); engine endpoints live in the database (`engines`, [ADR 0002](adr/0002-connections-engines-catalogs-bindings.md)). Trino is dialed through the connections dialer like every engine, so a loopback `TRINO_URL` needs its loopback range removed from `BALEIA_CONNECTIONS_DENY_CIDRS` |
| `POLARIS_URL` | `http://localhost:8181` | Polaris REST API endpoint |
| `POLARIS_CLIENT_ID` / `POLARIS_CLIENT_SECRET` | _(unset)_ | Credentials stored for a `polaris` connection created without any; both must be set |
| `PUBLIC_URL` | `http://localhost:8080` | Externally reachable URL (used for presigned links) |
| `BALEIA_ANALYTICS_UMAMI_WEBSITE_ID` | _(unset)_ | The operator's own [Umami](https://umami.is) website id, for measuring how an instance is used (for example a public demo). Unset, the default, Baleia sends nothing anywhere. Set, every page of the app loads the Umami tracker, which counts page views without cookies; query strings (workspace, catalog, table, Explore query) are never sent. It must be a UUID: an invalid value stops the server at startup |
| `BALEIA_ANALYTICS_UMAMI_SCRIPT_URL` | `https://cloud.umami.is/script.js` | The tracker script. Set it to your own Umami's `/script.js` when you host it; it must be an absolute `http(s)` URL without credentials. Only used when the website id is set |
| `S3_ENDPOINT` | `localhost:9000` | Endpoint of any S3-compatible store (AWS S3, RustFS, MinIO, Ceph RGW, Google Cloud Storage, Oracle Object Storage), as host[:port] |
| `S3_ACCESS_KEY` | `rustfsadmin` | S3 access key |
| `S3_SECRET_KEY` | `rustfsadmin` | S3 secret key |
| `S3_BUCKET` | `baleia` | S3 bucket for query results, under `query-results/`, where Baleia puts, gets, lists and deletes objects ([Result storage](install.md#result-storage)) |
| `S3_REGION` | _(empty)_ | SigV4 signing region. Empty discovers it (AWS, RustFS, MinIO); set it for stores that require it, e.g. `sa-saopaulo-1` on Oracle Object Storage |
| `S3_USE_SSL` | `false` | Enable TLS for S3 connections. Off, query results and SQL text cross the network in clear, and the API and worker warn about it at startup unless the endpoint is loopback |
| `BALEIA_COLD_S3_ENDPOINT` / `_REGION` / `_USE_SSL` / `_ACCESS_KEY` / `_SECRET_KEY` | the `S3_*` value | Store and credential of the audit and query history [cold copies](operations.md#storage-credentials). The buckets are `BALEIA_AUDIT_COLD_BUCKET` and `BALEIA_QUERY_HISTORY_COLD_BUCKET`. The two keys go together, and an endpoint of its own needs both: the process does not start otherwise. `_USE_SSL` is `true` or `false` |
| `BALEIA_DATA_POLICY_S3_BUCKET` / `_ENDPOINT` / `_REGION` / `_USE_SSL` / `_ACCESS_KEY` / `_SECRET_KEY` | the `S3_*` value | Store and credential of the signed [data policy bundles](data-policies.md#where-the-bundles-are-stored), under the same rules. Unset, they stay in `S3_BUCKET` |
| `SMTP_HOST` / `SMTP_PORT` / `SMTP_USER` / `SMTP_PASSWORD` / `SMTP_FROM` | — | Outbound email (password reset, invites) |
| `BALEIA_DEFAULT_LOCALE` | `en` | Fallback language for transactional e-mails when the recipient has no `users.locale` (`en` or `pt-BR`) |
| `RATE_LIMIT_RPS` | `60` | Max requests per second (rate limiter) |
| `RATE_LIMIT_BURST` | `10` | Rate limiter burst size |
| `BALEIA_STATEMENT_TIMEOUT` | `30m` | Per-statement execution timeout; enforced by the worker and by the engine (Trino: `query_max_execution_time`) |
| `BALEIA_RECONCILE_INTERVAL` | unset | Apply binding reconciliation on a schedule (at least `5m`); unset: no schedule, only `POST /engines/{id}/reconcile` |
| `BALEIA_RECONCILE_MAX_ACTIONS` | `20` | Changes one reconcile run may apply; the rest are reported |
| `BALEIA_METADATA_SYNC_INTERVAL` | `15m` | How often every catalog's metadata snapshot is refreshed (at least `5m`) |
| `BALEIA_MAINTENANCE_MAX_CONCURRENT_RUNS` | `4` | Automatic Iceberg maintenance runs in progress at once, across tables (#500) |
| `BALEIA_TABLE_HEALTH_MAX_ENGINE_TABLES` | `500` | Iceberg tables a health pass reads through the engine for one metastore catalog, Glue or Hive Metastore (#997, #1005); the tables past it, in database and table order, are skipped and logged |
| `BALEIA_ICEBERG_MAINTENANCE_MIN_RETENTION` | `1h` | Minimum retention projected into managed Iceberg catalogs for `expire_snapshots` and `remove_orphan_files`; table parameters below the floor a catalog has loaded are refused (at least `1m`). Changing it, including the first deploy that introduces it, changes the catalog version: every managed Iceberg catalog is re-created on its engine once, and until that reconcile the old floor (Trino's `7d`) still applies |
| `BALEIA_EXECUTION_TIMEOUT` | `2h` | Cap for a whole execution: all statements run in one engine session, so a script may take statements × statement timeout, capped by this |
| `BALEIA_REQUIRE_CATALOG_SCOPE` | `false` | Fail user queries closed when the Trino guard is older than the catalog scope (plugin `0.10.2`) instead of only logging a warning at startup ([ADR 0018](adr/0018-workspace-catalog-scope.md)) |
| `BALEIA_SQE_ENABLED` | `false` | Experimental: offers the SQE query engine. With `true`, the API and worker do not start without `BALEIA_SQE_SCOPE_KEY`. See [SQE](sqe.md) |
| `BALEIA_SQE_SCOPE_KEY` | — | PEM EC P-256 private key that signs the SQE catalog scope, or an `@baleia-secret[...]` reference to it ([secrets.md](secrets.md)). Make one with `openssl ecparam -name prime256v1 -genkey -noout`. The public key is served without authentication at `/api/v1/sqe/scope/jwks.json`, which SQE must reach over HTTPS ([rotating the key](operations.md#rotating-the-sqe-scope-key)); without a key it answers 404. Required when `BALEIA_SQE_ENABLED` is `true`. A value that is not a P-256 key stops the start, whether or not SQE is enabled. The `issuer` in SQE's catalog scope settings must be `PUBLIC_URL` |
| `BALEIA_SQE_SCOPE_KEY_SECONDARY` | — | A second P-256 key, private or public, that is published beside `BALEIA_SQE_SCOPE_KEY` and never signs, for rotating it. It needs the primary |
| `BALEIA_WEBHOOKS_ENABLED` | `true` | Register and deliver workspace webhooks; off drops their events at the producer ([ADR 0022](adr/0022-shared-realtime-backbone.md)) |
| `BALEIA_REDIS_URL` | _(unset)_ | Redis address (for example `redis://localhost:6379/0`) of the shared real-time, cache and rate-limit backbone. Empty runs without it, which is only correct for one replica; the Helm chart sets it to its in-chart Redis by default (`redis.enabled`) ([ADR 0022](adr/0022-shared-realtime-backbone.md)) |
| `BALEIA_REDIS_PREFIX` | `baleia` | Key prefix for every Redis key Baleia writes, so several deployments can share one Redis |
| `BALEIA_WORKLOAD_ENABLED` | `false` | Record each run's workload class and admit it through its engine queue (#399); off, runs start immediately and are never `queued` |
| `BALEIA_BI_GATEWAY_ADDR` | _(unset)_ | Start the BI gateway listener on this address, e.g. `:8443`; unset disables the gateway (ADR 0017). It serves Trino's protocol at the server root, not under `/api/v1`. The Helm chart renders it from `biGateway.enabled`/`biGateway.port` and adds the dedicated Service/Ingress |
| `BALEIA_BI_GATEWAY_URL` | _(unset)_ | Externally reachable base URL the gateway rewrites Trino `nextUri`/`infoUri`/`partialCancelUri` to, e.g. `https://bi.example.com`. Set it to an **HTTPS** URL when TLS terminates before the gateway; unset derives the scheme and host from each request (local use only). A startup warning is logged when it is unset. The chart renders it from `biGateway.publicURL` |
| `BALEIA_BI_GATEWAY_SECRET` | _(unset)_ | HMAC key shared by every replica that signs and validates the gateway's rewritten Trino URIs; required (at least 32 characters) when `BALEIA_BI_GATEWAY_ADDR` is set. It must be the same value on every replica and must not be per-pod. In the chart it is the Secret key `BALEIA_BI_GATEWAY_SECRET` (`secrets.values` or `existingSecret`) |
| `BALEIA_BI_MAX_CONCURRENT_PER_KEY` | `5` | Running BI statements one key may have; a new statement over it gets HTTP 429. `0` disables the per-key limit |
| `BALEIA_BI_MAX_CONCURRENT_PER_WORKSPACE` | `20` | Running BI statements one workspace may have across its keys; over it HTTP 429. `0` disables the per-workspace limit |
| `BALEIA_TRINO_RESOURCE_GROUPS_ENVIRONMENT` | `production` | Environment the managed Trino resource groups are published under (#635); must match the handed-over cluster's `node.environment` |
| `BALEIA_WORKLOAD_ADAPTIVE_QUEUED_THRESHOLD` | `20` | With workload management on, admit only `interactive` runs while the Trino cluster has more queued queries than this (`0` disables the trigger; [adaptive admission](operations.md#adaptive-admission-trino)) |
| `BALEIA_WORKLOAD_ADAPTIVE_BLOCKED_THRESHOLD` | `10` | The same, for blocked queries |
| `BALEIA_WORKLOAD_ADAPTIVE_MEMORY_HEADROOM_PCT` | `10` | The same, when the cluster's free memory falls below this percentage |
| `BALEIA_RESULT_MAX_ROWS` | `1000000` | Max rows buffered per statement result before truncation |
| `BALEIA_LOB_MAX_BYTES` | `1048576` | Max bytes an Oracle engine reads from one CLOB/NCLOB/BLOB value into a result (1 MiB) |
| `BALEIA_RESULT_MAX_BYTES` | `536870912` | Max Arrow bytes per statement result before truncation |
| `BALEIA_SCHEDULES_ENABLED` | `true` | Ensure recurring Temporal Schedules (Lens pollers, table health, retriever) at worker boot |
| `BALEIA_CONNECTIONS_DENY_CIDRS` | _(unset)_ | Comma-separated CIDRs that connections may never reach. The dialer hardcodes no ranges, so this is the operator's deny policy; it always wins over `BALEIA_CONNECTIONS_ALLOW_CIDRS`. The Helm chart ships `127.0.0.0/8,::1/128,0.0.0.0/8,::/128` as its default; cloud-metadata ranges (e.g. `169.254.0.0/16` on OKE/AWS) are **not** denied by default — add them for your environment. The deny and allow lists apply to every connection to a host an administrator supplies: engines, catalogs, the assistant's provider and the identity providers (OIDC issuer, signing keys and token endpoint, LDAP server), so an identity provider on loopback needs its range removed from the deny list. See [ADR 0011](adr/0011-direct-connections-security.md) |
| `BALEIA_CONNECTIONS_ALLOW_CIDRS` | _(unset)_ | If set, connections may only reach these comma-separated CIDRs. An explicit `BALEIA_CONNECTIONS_DENY_CIDRS` entry still wins |
| `BALEIA_CONNECTIONS_CREATE` | `admins` | Who may create and edit connections: `admins` (the default), or `everyone`. The CIDR lists bind admins too; `everyone` is for deployments where every authenticated user may point connections at approved hosts |
| `BALEIA_LOG_LEVEL` | `info` | Lowest level the API, the worker and `cmd/migrate` log: `debug`, `info`, `warn` or `error`. They log JSON lines to stdout; a line logged during a traced request or activity carries its `trace_id` and `span_id` (#379) |
| `BALEIA_PLUGIN_VERSION` | `0.10.2` | The catalog-store plugin version Baleia expects on Trino; **Settings → System** compares it with what the plugin reports. Keep it equal to the chart's `trino.plugin.version`. Below `0.10.2` the guard does not enforce the catalog scope; with data policies it must be `0.11.0` or later |
| `BALEIA_TRINO_EVENTS_TOKEN` | _(unset)_ | Bearer token Trino's HTTP event listener sends to `POST /internal/trino/query-events` (at least 32 characters). Set, the API records each completed query as it ends; unset, the endpoint does not exist. The chart wires both sides with `trino.queryEvents.enabled` (#406) |
| `BALEIA_PPROF_ADDR` | _(unset)_ | Where the API and the worker serve the Go runtime profiles (`/debug/pprof/`), e.g. `127.0.0.1:6060`; unset serves none. The listener has no authentication: bind it to loopback or a port only reachable from the pod (`kubectl port-forward`), never to a public interface (#380) |
| `BALEIA_METRICS_ENABLED` | `true` | Serve Prometheus metrics at the API's `/metrics` (the catalog is `internal/metrics`, #87) |
| `BALEIA_METRICS_TOKEN` | _(unset)_ | When set, `/metrics` (API and worker) needs `Authorization: Bearer <token>`; it is never behind the user JWT. A credential: in the chart it is the optional Secret key `BALEIA_METRICS_TOKEN` (`secrets.values` or `existingSecret`), never `config` |
| `WORKER_HEALTH_PORT` | `8081` | The worker's liveness listener (`/healthz`) |
| `BALEIA_WORKER_METRICS_ADDR` | `:9090` | The worker's listener for `/metrics` (Temporal SDK, pool, build) and `/healthz`; empty disables it |
| `BALEIA_DB_MAX_CONNS` | api `20`, worker `10` | Size of Baleia's own database pool (observable as `baleia_db_pool_*`) |
| `BALEIA_DB_MIN_CONNS` | `2` | Connections the pool keeps open |
| `BALEIA_DB_MAX_CONN_LIFETIME` | `1h` | Recycle pool connections after this long |
| `BALEIA_DB_MAX_CONN_IDLE_TIME` | `30m` | Close pool connections idle for this long |
| `BALEIA_DB_HEALTH_CHECK_PERIOD` | `1m` | How often the pool checks idle connections |
| `BALEIA_DB_STATEMENT_TIMEOUT` | `1m` | `statement_timeout` on Baleia's own sessions (not user queries, which use `BALEIA_STATEMENT_TIMEOUT`); `0` disables it |
| `BALEIA_DB_IDLE_IN_TX_TIMEOUT` | `1m` | `idle_in_transaction_session_timeout`: a leaked transaction is ended and its locks released; `0` disables it |
| `BALEIA_DB_LOCK_TIMEOUT` | `30s` | `lock_timeout` on Baleia's own sessions; `0` disables it |
| `BALEIA_HTTP_READ_HEADER_TIMEOUT` | `10s` | Time a client has to send the request headers to the API |
| `BALEIA_HTTP_IDLE_TIMEOUT` | `2m` | How long an idle keep-alive connection to the API stays open |
| `BALEIA_HTTP_SHUTDOWN_TIMEOUT` | `20s` | How long the API drains in-flight requests on shutdown (keep it below the pod's termination grace period); `0` waits without a deadline |
| `BALEIA_HTTP_MAX_BODY_BYTES` | `8388608` (8 MiB) | Largest request body the API reads, in bytes; a larger one is answered `413` with the error code `payload_too_large`. The default is eight times the 1 MiB the spec allows for a SQL field, which leaves room for JSON escaping. Importing a content bundle (`POST /workspaces/{id}/spaces/{space_id}/import`) accepts eight times this value. Must be a whole number of at least 1 |
| `BALEIA_TRUSTED_PROXY_CIDRS` | _(unset)_ | Comma-separated CIDR blocks (or single addresses) of the reverse proxies in front of the API. When the connection comes from one of them, the client address is read from `X-Forwarded-For`; otherwise the header is ignored. Unset, every client address is the peer address of the connection. See [Behind a reverse proxy](#behind-a-reverse-proxy) |
| `BALEIA_FRAME_ANCESTORS` | _(unset)_ | Origins allowed to embed Baleia in a frame (an `<iframe>` in a portal), separated by spaces or commas: `self` for Baleia's own origin, or `http(s)` origins such as `https://portal.example.com` (a `*.` host wildcard and a port are accepted). Unset, framing is refused. See [Browser security headers](#browser-security-headers) |
| `BALEIA_SECRET_ENV_ALLOW` | _(unset)_ | When set, the only variables `@baleia-secret[env:VAR]` connection references may read: comma-separated names or prefixes ending in `*`. Unset, any variable but Baleia's own configuration ([secrets.md](secrets.md#which-variables-env-may-read)). Read once at startup |
| `BALEIA_SECRET_FILE_BASE_DIR` | _(unset)_ | Directory `@baleia-secret[file:name]` references resolve under ([secrets.md](secrets.md)); unset refuses `file:` references. Read once at startup |
| `BALEIA_SQLITE_ROOT` | _(unset)_ | Directory SQLite connections are confined to (symlinks resolved); unset disables the SQLite provider. The API and the worker must see the same files (shared volume) |
| `BALEIA_SQLITE_ALLOW_WRITE` | `false` | Let a SQLite connection that sets `read_write` open its file read-write; otherwise files open read-only |
| `BALEIA_TRINO_ADMIN_USER` | `baleia_admin` | Trino identity for catalog DDL/reconcile/maintenance (never user SQL) |
| `BALEIA_TRINO_PASSWORD` | — | Password of `BALEIA_TRINO_ADMIN_USER` on a coordinator that requires authentication. Baleia logs in with it on every request to `TRINO_URL` (default engine, catalog DDL, Lens) and impersonates the service and per-user identities, so Trino's access control must let that login impersonate them. Needs an `https` `TRINO_URL` and `BALEIA_ENCRYPTION_KEY`: the default engine stores a sealed reference to this variable, never the password. Unset: no authentication |
| `BALEIA_TRINO_CA_FILE` | — | PEM bundle trusted for the coordinator's certificate, besides the system roots (a private CA or a self-signed certificate). With the Helm chart, mount the bundle with `extraVolumes` and `extraVolumeMounts` |
| `BALEIA_TRINO_SERVICE_USER` | `baleia` | Worker fallback identity for executions |
| `BALEIA_TRINO_USER_IDENTITY` | `uuid` | Map Baleia users to Trino users: `uuid`→`u_<uuid>` or `email` |
| `BALEIA_DEFAULT_ENGINE_ID` | — | UUID the default Trino engine's OPA reports its status under ([data-policies.md](data-policies.md)); Baleia records those reports on the default engine, whose own id is unchanged. It must not be another engine's id: startup refuses it. The Helm chart generates it once when data policies are on |
| `BALEIA_DATA_POLICIES` | `off` | Row filters and column masks ([ADR 0028](adr/0028-data-policies-opa-trino.md), [ADR 0033](adr/0033-external-data-policies-and-tags.md), [data-policies.md](data-policies.md)): `off`, `opa` (Baleia runs OPA) or `external` (the customer's own OPA governs). With `opa`, policies apply only to catalogs bound to engines whose `data_policies` flag is on; binding a catalog that has policies to an engine without it is refused (`data_policies_unenforced`), and Baleia publishes an initial revision without policies when none is published, so the engines OPA gates can become ready. With `external`, Baleia's own policies are kept but read-only (409 `data_policies_external`), and every catalog is withheld from engines that do not ask the OPA (SQE, and Trino engines with `data_policies` off); a query on a withheld catalog fails with `data_policies_unenforced`. No signing key or OPA token is needed |
| `BALEIA_DATA_POLICY_LEASE` | `24h` | How long a published data policy bundle stays valid (at least `15m`): the longest a revocation can take while OPA cannot reach Baleia, and the longest OPA keeps serving users while Baleia is down. Baleia re-issues the revision before it ends |
| `BALEIA_DATA_POLICY_SIGNING_KEY` | — | PEM RSA private key that signs the bundle, or an `@baleia-secret[...]` reference to it ([secrets.md](secrets.md)); OPA verifies with its public key. The Helm chart passes it from the release's Secret. Required with `opa` |
| `BALEIA_OPA_TOKEN` | — | Bearer token OPA sends to `GET /opa/bundles/baleia.tar.gz` and `POST /opa/status` (at least 16 characters). Required with `opa`; without it both endpoints answer 404 |
| `BALEIA_DATA_POLICY_REGO_DIGEST` | release Rego | Digest of the Rego engines must run, for an operator's own Rego; an engine that reports another one is unhealthy (`data_policy_digest_mismatch`) |
| `BALEIA_OPA_VALIDATOR_URL` | — | Internal address of the OPA validator service (the Helm chart renders it when data policies are on). The worker calls it to check a catalog's hosted Rego; empty leaves hosted Rego validation unavailable. The API never runs OPA |
| `BALEIA_AGENTS_ENABLED` | `false` | Mount the agent management API and `/mcp` ([mcp.md](mcp.md)). Off by default |
| `BALEIA_AGENT_TOKEN_DEFAULT_TTL` | `720h` | Default lifetime of an agent token when `expires_in_days` is omitted |
| `BALEIA_AGENT_TOKEN_MAX_TTL` | `2160h` | Maximum accepted agent-token lifetime (90 days) |
| `BALEIA_AGENT_MAX_ROWS` | `5000` | Ceiling for an agent policy's `max_rows_returned` |
| `BALEIA_AGENT_MAX_RESULT_BYTES` | `1048576` | Ceiling for `max_result_bytes` (1 MiB) |
| `BALEIA_AGENT_MAX_QUERY_RUNTIME_SECONDS` | `900` | Ceiling for `max_query_runtime_seconds` |
| `BALEIA_AGENT_MAX_CONCURRENT_QUERIES` | `10` | Ceiling for `max_concurrent_queries` |
| `BALEIA_AGENT_MAX_QUERIES_PER_HOUR` | `2000` | Ceiling for `max_queries_per_hour` |
| `BALEIA_AGENT_MAX_TOOL_CALLS_PER_MINUTE` | `600` | Ceiling for `max_tool_calls_per_minute`, a token-bucket burst limit (not a strict rolling-minute quota) |
| `BALEIA_MCP_ALLOWED_ORIGINS` | _(unset)_ | Comma-separated `Origin` allow-list for `/mcp`; empty rejects any request that carries one |

## Behind a reverse proxy

The per-address limits (login, password reset and refresh requests) and the client address in the audit trail use the address of the client. Behind an ingress or load balancer the peer address of every connection is the proxy's, so all clients would share one limit and one audit address. Set `BALEIA_TRUSTED_PROXY_CIDRS` to the ranges the proxy connects from and Baleia reads the client from `X-Forwarded-For` instead:

- the header is read only when the connection comes from a listed range; from any other peer it is ignored;
- the entries are read from the right, skipping those that are themselves listed proxies, and the first remaining address is the client; entries to its left are whatever the client sent and are never used;
- when no usable entry is found, the client is the peer.

For an ingress controller whose pods run in `10.244.0.0/16`:

```yaml
config:
  BALEIA_TRUSTED_PROXY_CIDRS: "10.244.0.0/16"
```

List only proxies that set or append `X-Forwarded-For` themselves: a listed range that lets clients connect directly would let them choose their own address.

## Browser security headers

Every response of the API listener (the API, the web app, its static files and `/mcp`) carries:

| Header | Value |
|---|---|
| `X-Content-Type-Options` | `nosniff` |
| `Referrer-Policy` | `strict-origin-when-cross-origin` |
| `Content-Security-Policy` | `frame-ancestors 'none'; img-src 'self' data: blob:; media-src 'self' blob:; object-src 'none'; base-uri 'self'; form-action 'self'` |
| `X-Frame-Options` | `DENY` |

The policy also restricts where images, media and objects load from, the document base URL and where forms submit: only Baleia's own origin (plus `data:` and `blob:` for generated images and downloads). The last two headers together refuse to show Baleia inside a frame of another page. To embed it in a portal, list the portal's origin in `BALEIA_FRAME_ANCESTORS`; the `frame-ancestors` directive then becomes `<the list>` (the other directives stay) and `X-Frame-Options` is no longer sent, since it cannot name an origin:

```yaml
config:
  BALEIA_FRAME_ANCESTORS: "https://portal.example.com"
```

The policy does not include `default-src`, `script-src`, `style-src` or `connect-src`, and the headers do not include `Strict-Transport-Security`; HSTS belongs to the component that terminates TLS. The BI gateway listener speaks the Trino protocol and sends none of them.

## Store backend

Baleia's own metadata (users, workspaces, content, models, connections, catalogs, audit, snapshots) lives in PostgreSQL by default. MySQL 8 and MariaDB are supported through GORM's MySQL dialector. The `DATABASE_URL` DSN alone selects the dialector; there is no separate backend setting.

| Backend | `DATABASE_URL` example |
|---|---|
| PostgreSQL | `postgresql://baleia:baleia@localhost:5432/baleia?sslmode=disable` |
| MySQL 8 / MariaDB | `baleia:baleia@tcp(localhost:3306)/baleia?parseTime=true` |

Baleia infers the backend from the DSN: `postgres://`/`postgresql://` → PostgreSQL, `@tcp(`/`@unix(` → MySQL. A MySQL/MariaDB DSN must use the go-sql-driver form, not a URL.

The schema is created and evolved by the versioned Go migrations in `internal/store` (`store-up`, also applied at API start). Both backends are exercised by the test suite.

Caveats:

- ADR 0020 removed or redesigned what GORM cannot express without handwritten SQL: no PL/pgSQL functions or triggers (effective roles are computed in Go), no table partitions (audit retention uses plain tables), no `pg_trgm` (search is a portable Go implementation), and no advisory locks (transactions and row locks instead).
- The bundled Trino catalog-store plugin reads its registry over PostgreSQL and logs in as the `baleia_trino` role, which the API and `store-up` bootstrap on PostgreSQL. A MySQL/MariaDB store serves the API and worker, but does not provide that plugin's registry path.
- **The query-execution path is unchanged.** User SQL, Trino and the direct engines keep their own dialect layer and never go through the store; only Baleia's own metadata does.

## Credential encryption

Connection credentials are stored as `v1:<key-id>:<base64>` envelopes: AES-256-GCM under a key derived (HKDF-SHA256) from `BALEIA_ENCRYPTION_KEY`, with the connection id as additional authenticated data, so a ciphertext copied to another connection does not open. A value that cannot be opened is reported as `credentials_unreadable`; it is never used as if it were the secret.

- **Fresh install:** set `BALEIA_ENCRYPTION_KEY` to a random value (`openssl rand -hex 32`) before the first start. Neither the API nor the worker starts without it.
- **Upgrading from `JWT_SECRET`-encrypted credentials:** set `BALEIA_ENCRYPTION_KEY`, keep the existing `JWT_SECRET`, then run the one-shot, idempotent migration (`make migrate-credentials`, or `/migrate -cmd=credentials` in the image). It requires a valid `JWT_SECRET` to open the legacy values. Rows that cannot be decrypted are listed by id and left untouched; re-enter those credentials.
- **Rotating the key:** move the old value to `BALEIA_ENCRYPTION_KEY_PREVIOUS` and set the new `BALEIA_ENCRYPTION_KEY`. Values are read with either key, but reading never re-seals them. Run `make migrate-credentials` (or `/migrate -cmd=credentials`) to move every envelope, and the data key of every stored query result, to the new key; only after it reports no failures is it safe to drop `BALEIA_ENCRYPTION_KEY_PREVIOUS`. Envelopes left on the old key become `credentials_unreadable` once it is removed, and results left on it can no longer be read.

See also [secrets.md](secrets.md) for external secret references and the catalog registry at rest.
