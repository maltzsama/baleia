---
description: "Run the experimental SQE engine with Baleia: settings for Baleia and SQE, registering the engine, TLS, what users can do, limitations and fixes."
---

# SQE (experimental)

> **Experimental.** Support for [SQE](https://github.com/schubergphilis/sqe) may
> change. This guide was tested with SQE 0.59.1, Apache Polaris 1.9.0 and
> Keycloak 26.7.0.

SQE is a query engine for Iceberg tables. Baleia sends each statement to it over
Arrow Flight SQL with the signed-in user's own token, so Polaris decides what
that user can read and write. Baleia also sends a signed list of the catalogs of
the user's workspace, which SQE must enforce. It works with or without Trino.
The design is in [ADR 0032](adr/0032-sqe-experimental-engine.md).

## What you need

- **Apache Polaris** that accepts your identity provider's access tokens and
  vends storage credentials. SQE works with Iceberg catalogs of Polaris only.
- **A Polaris connection in Baleia** with its catalogs added
  ([Polaris connection](connections/polaris.md)). Turn on **Per-user identity**
  on it ([administration](guides/administration.md)).
- **An OIDC provider in Baleia** ([administration](guides/administration.md)).
  Only users who sign in through it can use SQE. Its access tokens must be JWTs
  with `sub`, `jti` and `azp` claims, and `azp` must be the client ID that Baleia
  uses. See [The token](#the-token).
- **SQE 0.59.1** that the Baleia API and worker can reach. SQE must reach the
  identity provider, Polaris, the object storage and Baleia.
- **HTTPS in front of Baleia.** SQE fetches Baleia's public key from it.

## Set up Baleia

SQE is off until you turn it on. Baleia signs the catalog list with its own
EC P-256 key. Make one:

```bash
openssl ecparam -name prime256v1 -genkey -noout -out sqe.pem
```

With the Helm chart, set `PUBLIC_URL` to the address of Baleia and turn SQE on:

```yaml
config:
  PUBLIC_URL: https://baleia.example.com
  BALEIA_SQE_ENABLED: "true"
```

Give it the key. With `secrets.create`, pass the file:

```bash
helm upgrade <release> <chart> -n <ns> -f values.yaml \
  --set-file secrets.values.BALEIA_SQE_SCOPE_KEY=sqe.pem
```

With `existingSecret`, add the key `BALEIA_SQE_SCOPE_KEY` to that Secret, then
upgrade and restart the API and worker.

Without the chart, set these in the environment of both the API and the worker:

```bash
export PUBLIC_URL=https://baleia.example.com
export BALEIA_SQE_ENABLED=true
export BALEIA_SQE_SCOPE_KEY="$(cat sqe.pem)"
```

The key can also be an [`@baleia-secret` reference](secrets.md). With SQE on and
no key, the API and worker do not start.

The public half of the key is at
`https://baleia.example.com/api/v1/sqe/scope/jwks.json`. It needs no sign-in.

To change the key, publish the new one as `BALEIA_SQE_SCOPE_KEY_SECONDARY`
before it signs anything. Follow
[Rotating the SQE scope key](operations.md#rotating-the-sqe-scope-key).

## The audience

SQE accepts a token only if its `aud` claim holds the `audience` you set in SQE.
An identity provider may put no `aud` in an access token at all: the tested
Keycloak realm did not. Add one. In Keycloak, open Baleia's client, open its
dedicated client scope and add a mapper of type **Audience** with **Included
Custom Audience** `sqe` and **Add to access token** on. Users then sign in
again.

## Set up SQE

This `sqe.toml` is for one coordinator. Change the addresses, the certificate
paths and the catalog names.

```toml title="sqe.toml"
[coordinator]
flight_sql_port = 50051
trino_http_port = 0
# The container needs this much memory plus 2 GB.
memory_limit = "8GB"

[coordinator.tls]
cert_file = "/etc/sqe/tls/tls.crt"
key_file = "/etc/sqe/tls/tls.key"

[[auth.providers]]
type = "bearer_token"
issuer = "https://idp.example.com/realms/data"
jwks_url = "https://idp.example.com/realms/data/protocol/openid-connect/certs"
audience = "sqe"
user_claim = "preferred_username"

[session.catalog_scope]
mode = "binding"
client_id = "baleia"
issuer = "https://baleia.example.com"
jwks_url = "https://baleia.example.com/api/v1/sqe/scope/jwks.json"

[catalog]
# No /api/catalog here.
polaris_url = "https://polaris.example.com"
warehouse = "sales"
require_vended_credentials = true

[catalogs.sales]
polaris_url = "https://polaris.example.com/api/catalog"
warehouse = "sales"
require_vended_credentials = true

[catalogs.finance]
polaris_url = "https://polaris.example.com/api/catalog"
warehouse = "finance"
require_vended_credentials = true

[storage]
s3_endpoint = "https://s3.example.com"
s3_region = "us-east-1"
s3_path_style = true

[storage.tvf]
allow_inline_credentials = false
```

Start it with `sqe-server --config sqe.toml`.

What matters in it:

| Key | Why |
|---|---|
| `trino_http_port = 0` | Closes SQE's Trino endpoint, which is on port 8080 otherwise. Baleia does not use it. |
| `[[auth.providers]]`, `type = "bearer_token"` | SQE checks the user's token. `issuer` is the token's `iss`. `audience` must be a value in the token's `aud`. See [The audience](#the-audience). |
| `[session.catalog_scope]` `mode = "binding"` | SQE limits each session to the catalogs Baleia lists. With another mode Baleia refuses the server. |
| `client_id` | The OAuth client ID that Baleia signs users in with. SQE ignores the catalog list for any other client. |
| `issuer` | Baleia's `PUBLIC_URL`, exactly. |
| `jwks_url` | Baleia's public key. It must be HTTPS. Do not set `allow_insecure_jwks`: someone on the network could then swap the key. |
| `[catalogs.<name>]` | One per catalog. `<name>` and `warehouse` are the Polaris catalog name, with the same upper and lower case. |
| `require_vended_credentials = true` | SQE reads and writes files only with the short-lived credentials Polaris gives for each table. Leave out `s3_access_key` and `s3_secret_key`. |
| `[catalog]` | SQE requires it, and its `/readyz` check uses it. Give `polaris_url` **without** `/api/catalog`, unlike in `[catalogs.<name>]`: with it, `/readyz` answers `"polaris": "unreachable"`. Use one of your catalogs as `warehouse`, preferably one whose tables you do not compact with SQE ([known problems](#known-problems-of-sqe-0591)). |
| `allow_inline_credentials = false` | Refuses file functions that carry their own storage keys. Also leave `allowed_object_store_prefixes`, `tvf_prefixes`, `object_store_admin_roles` and `allow_all_object_stores` unset, so file functions cannot read storage with SQE's own access. |

For storage without HTTPS, add `s3_allow_http = true`.

At startup SQE logs that JWT audience validation is disabled. With the settings
above, that line is about its check of Baleia's catalog list, not about your
users' tokens.

**A private certificate.** If the identity provider or Baleia uses a certificate
from your own CA, start SQE with the environment variable `SSL_CERT_FILE` set to
a PEM file that holds that CA, and every other CA that SQE needs.

## Add workers

Workers share the reading of large tables. The coordinator and the workers use
the same file. Add this line to its `[coordinator]` section, after
`memory_limit`:

```toml
distributed_credentials = "vended"
```

Then add these sections at the end of the file:

```toml
[coordinator.transport]
http2_keepalive_timeout_secs = 300

[worker]
flight_port = 50052
memory_limit = "8GB"
spill_dir = "/tmp/sqe-spill"
```

- `distributed_credentials = "vended"`: workers get only the credentials Polaris
  gave for the table, never a storage key of their own.
- `http2_keepalive_timeout_secs = 300`: with the default of 10 seconds, a heavy
  query on a busy machine can fail. Workers read this key from
  `[coordinator.transport]` too, so one setting covers both ends.
- **The secret.** Make one with `openssl rand -hex 32`. Set the same value as
  `SQE_COORDINATOR__WORKER_SECRET` on the coordinator and
  `SQE_WORKER__WORKER_SECRET` on every worker. Without it the coordinator takes
  no workers.
- **Addresses.** On each worker, set `SQE_WORKER__COORDINATOR_URL` to the
  coordinator, such as `https://sqe.example.com:50051`, and
  `SQE_WORKER__ADVERTISE_URL` to the address the coordinator reaches that worker
  by, such as `https://sqe-worker-0.example.com:50052`. The name must resolve to
  that worker. Do not put `coordinator_url` in the shared file: the coordinator
  would then stop at startup, asking for `worker.worker_secret`.
- **Certificates.** Workers use `[coordinator.tls]` too, so give each a
  certificate that covers its own name, and put the CA of those certificates in
  `SSL_CERT_FILE` on the coordinator and the workers.

Start a worker with `sqe-server --mode worker --config sqe.toml`.

SQE reads small tables on the coordinator alone, so idle workers after a query
on a small table are expected. `distribution_threshold` (128MB by default) and
`distribution_file_threshold` (4 by default) under `[query]` set where that
changes.

## The token

Baleia passes the user's access token to SQE. When it cannot, the editor and the
engine's page say why:

| Code | What it means | What to do |
|---|---|---|
| `user_sign_in_required` | A local or LDAP account. | Sign in through the OIDC provider. |
| `user_token_expired` | Baleia has no usable token and could not renew it, or Polaris refused it. | Sign out and in again. If it stays, check that Polaris accepts the provider's tokens. |
| `user_token_client_mismatch` | The token's `azp` is not the client ID of the provider in Baleia. | Make the provider put its client ID in `azp`. Service account tokens do not work. |
| `user_token_unsupported` | The token is not a JWT, or has no `sub` or `jti`. | Change the provider so its access tokens are JWTs with both. |

When SQE itself refuses the token, a query fails with `permission_denied` and
`Invalid or expired bearer token`, and the engine's page says **The server
refused the check for your account**. Check `issuer`, `audience` and `jwks_url`
under `[[auth.providers]]`. SQE's log says which claim it did not accept.

Baleia renews tokens with a refresh token, so users must be allowed to get one.
In Keycloak that is the `offline_access` role
([administration](guides/administration.md)).

## Register the engine

1. In **Connections**, create the Polaris connection and add its catalogs.
   Each catalog's warehouse is the name SQE must use.
2. In **Engines**, choose **Register engine**. Pick **SQE (Experimental)**, give it
   a name and fill in **Host**, **Port** (50051), **TLS** and, for a private
   certificate, **CA certificate**. Choose the Polaris connection in
   **Catalog connection**. The catalogs of that connection appear on the engine,
   and so do those you add later.
3. Give a workspace access to the catalogs and add the users to it. Signing in
   through OIDC gives a user no workspace.
4. Sign in through the provider and open the engine's page. It says:
   - **Ready**: you can run queries.
   - **Blocked: nobody can use this engine**: SQE does not apply the catalog
     list. Check `mode` and `client_id`, then **Check again**.
   - **Not checked**: the message says why, for example that you have no catalog
     to check with, or that you use a local account.

**Test** on the engine's page only checks that the server answers. A real check
needs a user's token.

### Catalogs on the engine

The **Catalogs** tab of the engine lists every catalog of the connection:

- **Available**: SQE has it.
- **Not checked on the engine yet**: press **Check**. Baleia asks SQE with your
  token, so sign in through the OIDC provider first.
- **SQE has no catalog with this name**: add a `[catalogs.<name>]` section with
  exactly that name, restart SQE and press **Check**.
- **Unavailable: this catalog, or one on the same warehouse, has data policies
  that this engine does not apply**: it can still be used on Trino.

**Take off** removes a catalog from this engine from the next statement. Nothing
is deleted, other engines keep it, and it stays off until you press **Put back**.

## TLS

Keep **TLS** on. Every statement carries the user's access token.

- With a private CA, paste its PEM certificate into **CA certificate** of the
  engine's connection. The certificate of SQE must cover the host name you
  registered.
- With **TLS** off, tokens cross the network unencrypted, and whoever reads the
  traffic can act as that user. Baleia accepts it, warns in the registration form
  and in its log, and shows a warning on the engine's page to people who can see
  the connection. Turn it off only on a network you trust.

## What users see

- They choose SQE as the engine of a tab. The catalog list is that of their
  workspace.
- Short table names work, such as `orders` or `sales.orders`. Baleia completes
  them with the tab's catalog and schema.
- `USE schema`, `USE catalog.schema` and `SET CATALOG catalog` change the current
  tab only.
- Polaris decides what each user reads and writes. Being in the workspace grants
  nothing in Polaris.
- A catalog with published [data policies](data-policies.md) is not available on
  SQE, nor is a catalog on the same warehouse, and the editor says so. Both stay
  available on Trino. With `BALEIA_DATA_POLICIES=external` every catalog is left
  off SQE, since SQE does not ask the customer's OPA ([ADR 0033](adr/0033-external-data-policies-and-tags.md)).

## Limitations

- **Sign-in:** only OIDC users. No local or LDAP accounts.
- **Catalogs:** Iceberg in Polaris only.
- **Data policies:** none. A catalog with a published policy is left off SQE,
  and so is a catalog on its warehouse; with `BALEIA_DATA_POLICIES=external`
  every catalog is.
- **No transactions.** Every statement commits on its own. `BEGIN`,
  `START TRANSACTION`, `COMMIT`, `ROLLBACK`, `END`, `ABORT`, `SAVEPOINT` and
  `RELEASE` are refused, and so are `SET` and `RESET` of `WRITE_BRANCH` and
  `SNAPSHOT_PROPERTIES`. SQE would share them between all tabs of a user.
- **Also refused:** `SHOW CREATE SCHEMA`, and file functions such as
  `read_parquet` or a file path in `FROM`.
- **Not supported:** the BI gateway, retrievers, AI agents, monitoring and table
  maintenance.
- **Snapshots:** the **Snapshots** tab of a table shows no tags, and no branch
  but `main`: SQE lists only some of them and does not tell the two apart. A past
  version opens only when the names of the catalog, schema and table need no
  quotes. Time travel that you write needs
  [an alias](#known-problems-of-sqe-0591) to qualify columns.
- **Result size:** SQE refuses a result of more than 1,000,000 rows. Add a
  `LIMIT`, or raise `max_result_rows` under `[query]`. Baleia keeps at most
  `BALEIA_RESULT_MAX_ROWS` rows of a result ([configuration](configuration.md)).
- **Cancel** ends the query for the user, but SQE may keep using CPU for it.
- **A heavy join can stop SQE** from answering at all, health checks included,
  until you restart it.
- **Losing a worker** can fail the query that used it, with `worker_lost`. Run it
  again. A worker that has just restarted can fail a query the same way for a few
  seconds. If the statement wrote data, check the table first.

## Known problems of SQE 0.59.1

- **Compacting tables of one catalog fails.** On the catalog named in
  `[catalog] warehouse`, `ALTER TABLE t EXECUTE optimize` and
  `CALL system.rewrite_data_files(...)` fail with `not_found` and `404`. They
  work on the other catalogs.
- **Time travel needs an alias to qualify columns.** With `FOR VERSION AS OF`,
  `orders.*` and `orders.id` fail. Write
  `SELECT o.* FROM sales.eu.orders FOR VERSION AS OF <snapshot id> o`.
- **Names with capitals need quotes.** `CREATE TABLE Orders` keeps the capital,
  but `SELECT * FROM Orders` then looks for `orders` and does not find it. Write
  `"Orders"`, or create tables with lower-case names.

## Problems and fixes

| You see | Cause | Fix |
|---|---|---|
| SQE is not in **Engine kind** | SQE is off. | Set `BALEIA_SQE_ENABLED=true` on the API and worker. |
| The API or worker does not start, naming `BALEIA_SQE_SCOPE_KEY` | No key, or not a P-256 key. | [Set up Baleia](#set-up-baleia). |
| `engine_unreachable` when registering | Wrong host or port, or the certificate is not trusted. | Check the address and **CA certificate**. |
| **Blocked: nobody can use this engine** | `mode` is not `binding`, or `client_id` is not Baleia's client. | Fix `[session.catalog_scope]` and restart SQE. |
| **SQE has no catalog with this name** | SQE has no `[catalogs.<name>]` with that exact name. | Add it, restart SQE and press **Check**. |
| `Invalid or expired bearer token`, or **The server refused the check for your account** | SQE refuses the token. | Check `issuer`, `audience` and `jwks_url` in SQE, and SQE's log. |
| Permission errors on a table | Polaris grants. | Grant the user in Polaris. |
| A query fails with `worker_lost` | A worker stopped. | Run it again. If the statement wrote data, check the table first. |
| SQE stops answering | A heavy join. | Restart SQE. |
| SQE's `/readyz` says `"polaris": "unreachable"` | `[catalog] polaris_url` ends in `/api/catalog`, or SQE cannot reach Polaris. | Remove the path, check the address. |
| SQE does not start: `worker.coordinator_url is set but worker.worker_secret is empty` | `coordinator_url` is in the file the coordinator reads. | Set it with `SQE_WORKER__COORDINATOR_URL` on the workers. |
| A worker logs `coordinator has no worker registry` | The coordinator has no worker secret. | Set `SQE_COORDINATOR__WORKER_SECRET`. |
