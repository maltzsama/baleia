# 0032. SQE as an experimental federated engine

- Status: Accepted
- Date: 2026-12-23
- Issues: #1400 (epic), #1401 (validation), #1402 (this record)
- Builds on: [0002](0002-connections-engines-catalogs-bindings.md),
  [0006](0006-multi-engine-scope.md), [0015](0015-per-user-catalog-identity.md),
  [0018](0018-workspace-catalog-scope.md), [0028](0028-data-policies-opa-trino.md)

## Context

[SQE](https://github.com/schubergphilis/sqe) is an Iceberg-first query engine that speaks Arrow
Flight SQL. It passes each user's own bearer token on to the catalog manager, which is the premise
of ADR 0015. We want to offer it next to Trino, as an experiment.

The generic `flightsql` kind does not fit. It is a direct engine: it uses one stored credential for
everyone and assumes that the server reaches a single database. SQE reaches several catalogs.

#1401 tested SQE v0.59.1 with Polaris and Keycloak:

- Polaris decides what each user reads and writes. Invalid and expired tokens are refused.
- SQE's **signed catalog scope** limits a session to a list of catalogs, each `read_write` or
  `read_only`. It is a JWS (ES256) bound to the user's token by `sub` and `jti`.
- SQE requires the scope only for tokens of **one configured OAuth client**. For any other client's
  token it ignores the scope and says nothing.
- SQE keeps **one session per token**. `USE`, `SET` and an open transaction are shared by everything
  that uses the token, such as two editor tabs of one user.
- SQE does not read Baleia's data policies.
- Baleia can complete short table names before it sends a statement. A prototype ran 114 statements in
  two tabs on one token, with tables of the same name in two catalogs, and none reached the wrong one.
- `BEGIN` and `ROLLBACK` are SQE's own addition on top of Iceberg, which commits each write on its own.
  `CREATE`, `ALTER` and `DROP` are not undone by `ROLLBACK`.
- SQE parses SQL with the DuckDB syntax and adds its own functions.
- Cancelling a heavy query ends it for the client, but SQE goes on using CPU for it.
- With separate workers, losing a worker fails the running query, and the next one works. On a loaded
  machine a heavy query can also fail with the default connection keepalive.

## Decision

### Engine kind and catalogs

- SQE is a **federated** engine of kind `sqe`, over the existing Flight SQL client.
- The first version supports **Iceberg on Polaris only**. SQE speaks only Iceberg, and Polaris is the
  catalog manager #1401 tested.
- The catalogs are Polaris's. When registering SQE, the administrator picks the Polaris connection,
  and Baleia binds the catalogs of that connection to the engine. Nothing is linked by hand and no
  catalog is created or copied.
- A catalog must have the **same name in SQE as in Polaris** (the warehouse). Baleia checks this and
  shows a catalog that SQE does not have as unavailable. The administrator configures the catalogs in
  SQE and may take one off the engine in Baleia.

SQE does not depend on Trino: a deployment may have a Polaris connection and SQE, and no Trino at all.
Registering catalogs is a step of its own, and any engine can use the result.

A Polaris catalog is therefore **one** logical catalog in Baleia, used by Trino, by SQE or by both.
Workspace grants and data policies belong to it, so they hold on both engines.

### Identity and permissions

- **Polaris controls permissions, not Baleia.** Its grants for the signed-in user decide what the user
  reads and writes, and it vends the storage credentials for each table. Baleia adds no permission of
  its own.
- SQE must run with `require_vended_credentials = true`, and with `distributed_credentials = "vended"`
  when it has workers. Otherwise it may read files with its own storage key.
- SQE's file functions (`read_parquet`, `read_csv`, `read_json`) can read object storage with SQE's own
  key, outside Polaris. SQE denies this by default, and it must stay that way: no
  `allowed_object_store_prefixes`, `tvf_prefixes` or `object_store_admin_roles`, and
  `allow_all_object_stores = false`. By default it does accept keys written in the statement, so
  `allow_inline_credentials = false` must be set. The installation guide covers all of them.

- Only a user signed in through an identity provider runs SQL on SQE, with their own access token.
- Baleia refuses to open the session when there is no usable token, or when the token was not issued
  to the OAuth client that SQE scopes (`azp`). An opaque token, or one without a `sub` or a `jti`, is
  refused too.
- The connection to SQE uses **TLS by default**, because it carries each user's token. The administrator
  may turn TLS off and accept the risk: whoever can read that traffic can act as the user. Baleia then
  warns, in the registration form, on the engine's page, in the log and in the docs.
- Local and LDAP users, and work without a user, are refused. This is narrower than ADR 0015, which
  gives them the connection's account: SQE would not apply the workspace scope to that token.

### Workspace scope

- Every Flight call carries a scope signed by Baleia. It lists the catalogs that the workspace may
  use on that engine, from the same source as Trino's (`internal/execscope`).
- The scope says only which catalogs belong to the workspace, all as `read_write`. The exception is an
  operation that Baleia itself opens as read-only, such as a preview, which sends `read_only`.
- The scope is built again before each statement and is short-lived, so a revoked catalog stops at
  the next statement.
- Baleia signs with a dedicated ES256 key, not the key of the data policy bundles, and serves the
  public key as a JWKS over HTTPS. The JWKS can hold two keys, so that a key can be rotated.
- **Baleia checks that SQE enforces the scope**, before it uses an engine and again once the result
  expires, with the user's token:
  1. Without a scope, SQE must refuse the request. This fails when the token's client is not the scoped
     one or the scope is off.
  2. With a valid scope, SQE must find a catalog while the scope lists it, and must not find the same
     catalog once the scope leaves it out. The user needs no grant on it. This fails in SQE's `union`
     mode, which verifies the scope and then does not apply it.
- **If SQE fails a check, Baleia refuses it.** No session opens, and sessions that are already open
  cannot send another statement.
- The result is kept per OAuth client (the token's `iss` and `azp`) and per process: a pass for at
  most one minute, so a server that stops applying the scope is noticed within that time, and a failure
  for ten seconds. A failure also drops the passes of the other clients.
- **If a check cannot run for one user**, because the token expired or SQE has none of the workspace's
  catalogs, only that user is refused, until it can run. It says nothing about the engine.

### Data policies

- Row filters and column masks are out of scope until SQE supports OPA, proposed in
  schubergphilis/sqe#24.
- Until then a catalog with any published policy is **left out of the signed scope**, so it cannot be
  reached through SQE, and the UI says why. It stays available on Trino.
- Publishing a policy is never blocked because of SQE. The scope is built for each statement, so the
  catalog leaves SQE at the next one.

### Session state

Session state belongs to the client, as with Trino. Each Baleia session keeps its own, so two tabs of
one user never affect each other, and Baleia does not use the state SQE keeps per token.

- **`USE` and `SET CATALOG`** change the catalog and schema of the Baleia session, which start as the
  target the user picked. They are not sent to SQE. Baleia checks first that the catalog is in the
  workspace scope.
- **Short table names work.** Flight SQL has no catalog or schema per request, so Baleia completes the
  names with the session's catalog and schema before it sends the statement. It leaves CTEs, aliases
  and full names alone, and never rewrites the rest of the text. If it cannot analyse a statement, it
  says so; it never lets SQE guess with its own default. `CALL`, `SHOW` and `DESCRIBE` are completed
  too: in `CALL` the names go inside the strings, and a `SHOW SCHEMAS`, `TABLES` or `VIEWS` that
  names nothing gets an `IN`. `SHOW CREATE SCHEMA` is refused, as SQE answers it from its own default
  catalog.
- **Each statement commits on its own.** `BEGIN`, `COMMIT` and `ROLLBACK` are refused with a clear
  message: in SQE an open transaction is shared by every tab of the token.
- **`SET WRITE_BRANCH` and `SET SNAPSHOT_PROPERTIES`** are refused too. SQE keeps them per token, so one
  tab would change where or how another one writes.
- **`SET SESSION`** goes to SQE, which refuses it over Flight SQL because it has no session properties
  there. It changes nothing for other tabs. If a later SQE accepts it per token, Baleia must refuse it.
- **Every other statement goes to SQE**, including `CALL`, `SHOW` and `DROP`, with short names
  completed. Known SQE problems are documented, not blocked, and SQE's errors reach the user.

### Cancel and workers

- Cancel uses Flight SQL's `CancelQuery`; SQE does not know `CancelFlightInfo`. The docs say that a
  cancelled query may keep using the engine for a while.
- The setup guide for SQE with workers covers the keepalive setting. Baleia does not retry a query
  that lost its worker; it shows a clear error.

### Dialect

- SQE has a dialect of its own, `sqe`, for the editor and the SQL analysis: the DuckDB syntax that SQE
  parses, with SQE's functions. It does not derive from the Trino dialect.

### Experimental status

- SQE is off by default behind a deployment setting, and labelled experimental in the UI and docs.
- It leaves that status when the identity, scope and policy rules have automated tests against a real
  SQE, with and without workers, and connection accounts can be scoped.

## Consequences

- The administrator configures the catalogs in SQE with the names they have in Polaris. Another name
  makes the catalog unavailable; it never points at the wrong one silently, as long as SQE's own
  configuration maps the name to the warehouse of that name.
- The operator must configure SQE's `[session.catalog_scope]` with Baleia's OAuth client, issuer and
  JWKS URL, and with `mode = "binding"`. SQE must reach that URL.
- Users without an identity provider cannot use SQE; where there is a Trino, they keep using it.
- Deployments that use Trino see no change.
- Other catalog managers (Unity, Lakekeeper, Nessie, Glue, Hive, generic Iceberg REST) are not offered.
- The BI gateway, agents, retrievers, maintenance and monitoring do not use SQE.

## Current compliance

The setting that enables SQE (`BALEIA_SQE_ENABLED`) takes effect since #1448, when the protections
above were in place; with it, the API and worker do not start without `BALEIA_SQE_SCOPE_KEY`. The
steps of #1400 follow this record, one issue and one PR each. What the code must do, besides the
engine itself:

- Binding the catalogs of a connection to an engine that already has them. Baleia does this in the
  store, on the existing logical catalog, and not through adoption
  (`internal/bindings/lifecycle.go`), which would split one warehouse in two (#1440).
- Iceberg catalogs without Trino. Execution, workspace grants and metadata already work from bindings and
  connections, and a catalog can be registered from its connection alone, updated and deleted without an
  engine. It has no Trino definition of its own to sync; binding it adds an ordinary binding.
- The data policy rule for SQE is in place: a catalog with published policies is left out of the scope,
  and `requireEnforcingEngines` skips SQE.
- A test with vended credentials. The rig of #1401 gave SQE a storage key of its own.
- Per-user tokens and the signed scope in the Flight SQL client are in place, and so is cancel: SQE is
  told with `CancelQuery` when a statement is abandoned.
- Completing short table names. The prototype of #1401 is not production code, its queries were mostly
  benchmarks, and it parsed SQL as Trino. It must be written and tested again with the `sqe` dialect.

## Alternatives considered

- **The generic `flightsql` kind.** Rejected: one credential for everyone, and no scope.
- **A direct engine with native catalogs.** Rejected: the same warehouse would become a second logical
  catalog, and a data policy on the first one would not stop queries through the second.
- **Linking each SQE catalog to a Baleia catalog by hand.** Rejected: the catalogs already exist in
  Polaris, and a wrong link would apply one catalog's rules to another.
- **Every catalog manager from the start.** Rejected for an experiment: each one needs its own tests of
  identity and scope.
- **The Trino dialect.** Rejected: SQE does not parse SQL as Trino does, and its roadmap moves clients
  from Trino to Flight SQL.
- **SQE's Trino-compatible HTTP endpoint with the Trino engine.** Rejected: that engine relies on
  Baleia's Trino plugin and on impersonation, and Flight SQL returns Arrow without conversion.
- **The connection's account for users without a token.** Rejected for now: SQE ignores the scope
  for it, so the user could reach catalogs outside the workspace.
- **Checking catalogs by parsing the SQL in Baleia.** Rejected as the control: a view or a missed
  syntax would get past it. SQE enforces the scope where it resolves names.
- **Refusing `USE` and requiring full names.** Rejected: Baleia can hold that state itself, as it does
  for Trino.
- **Transactions of several statements.** Rejected: Iceberg does not have them, and SQE's version leaves
  a table dropped after a `ROLLBACK`.
- **Several SQE sessions per token.** Rejected: SQE keeps one by design, and the client can hold the
  state, as Trino clients do.
