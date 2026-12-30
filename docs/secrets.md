# Secrets

## Connection credentials at rest

Connection credentials are sealed with `BALEIA_ENCRYPTION_KEY` (AEAD, bound to
the connection row) in `catalog_connections.credentials_enc`. `JWT_SECRET` never
encrypts them.

The data keys of stored query results are sealed under the same key, in a
derivation domain of their own. To rotate it, set the new key, keep the old one
in `BALEIA_ENCRYPTION_KEY_PREVIOUS` and run `migrate -cmd=credentials`, as
described in [Rotating the encryption key](operations.md#rotating-the-encryption-key).

## Query results at rest

The rows of a query are encrypted by the worker before they reach object storage,
each result under a key of its own. That key is sealed with
`BALEIA_ENCRYPTION_KEY` and kept in Baleia's database, never in the bucket
([ADR 0036](adr/0036-encrypted-query-results.md)). Results are deleted, key and
object, after `BALEIA_RESULT_RETENTION`.

A reader of the bucket or of its backups sees ciphertext, object names and sizes.
Whoever has the bucket, the database and the encryption key reads every result
that still has a key. Deleted keys stay, sealed, in database backups until those
expire, and the cold copies of the query history, which hold the SQL but no rows,
are not encrypted.

## Identity-provider tokens

With an OIDC provider, Baleia keeps each user's access and refresh tokens from
sign-in (#648) so it can send the access token to the catalog manager on the
user's behalf. They are sealed with `BALEIA_ENCRYPTION_KEY` in `user_idp_tokens`,
renewed when they near expiry, and deleted when the user signs out, is
suspended, or the provider is disabled or removed. The tokens only reach the
catalog for connections set to per-user identity ([ADR 0015](adr/0015-per-user-catalog-identity.md)).

## External secret references

A connection credential **can instead hold a reference**, so the secret never
lives in Baleia's database:

```
@baleia-secret[env:VAR]
@baleia-secret[file:name]
```

- `env:` reads `VAR` from the process environment (upper-case names only),
  but never Baleia's own configuration (see below).
- `file:` reads `BALEIA_SECRET_FILE_BASE_DIR/name`; the name must not contain a
  path separator or `..`. The read is confined to that directory: a symlink
  inside it may point within it through a **relative** target (as the
  `name -> ..data/name` links of a mounted Kubernetes Secret do). A symlink
  with an absolute target is refused even when it points inside the
  directory, so convert absolute links to relative ones; an unresolvable
  reference yields an empty secret.

Baleia stores the **reference** (not the value), resolves it for its own use
(browsing, connection tests) with the same rules, and projects the reference
into the Trino catalog registry. The Trino plugin (v0.9.2+) resolves it at boot
and on every `CREATE CATALOG` — so a secret rotation only needs the mounted file
or the environment variable to change, no DDL.

Operators mount **the same secret** into both Baleia and Trino:

```yaml
# both services
environment:
  - MY_SECRET_FILE_DIR=/run/secrets
volumes:
  - ./secrets:/run/secrets:ro
```

```sql
CREATE CATALOG lake USING iceberg WITH (
  "iceberg.rest-catalog.oauth2.token" = '@baleia-secret[file:polaris-token]'
);
```

The registry row keeps the placeholder; `trino_catalog_registry` never holds the
plaintext. `catalog_version` is hashed over the **resolved** values on both
sides, so Baleia and the plugin agree; a divergence surfaces as
`secret_mismatch`, never a silent drift.

`BALEIA_SECRET_FILE_BASE_DIR` is the directory `file:` references resolve
under. Without it, `file:` references are unavailable.

### Which variables `env:` may read

The API's environment holds its own secrets (`JWT_SECRET`,
`BALEIA_ENCRYPTION_KEY`, the data policy signing key). Whoever may write a
connection could otherwise name one of them and point the connection at a
server they control, which would receive the value as a password. So `env:`
never reads Baleia's own configuration: `BALEIA_*`, `JWT_SECRET`,
`DATABASE_URL`, `PUBLIC_URL`, `PORT`, `WORKER_HEALTH_PORT`, `CI`,
`RATE_LIMIT_*`, `POLARIS_*`, `TRINO_*`, `TEMPORAL_*`, `S3_*`, `SMTP_*`,
`OTEL_*`, and the cloud SDKs' `AWS_*`, `GOOGLE_*` and `AZURE_*`. Any other
variable may be read, as before.

`BALEIA_SECRET_ENV_ALLOW` narrows that further: when set, `env:` reads only
the variables it lists (comma-separated names, or prefixes ending in `*`). It
may name one of the variables above on purpose. A lone `*`, or a value that
names nothing (`,`), is refused at startup.

```bash
BALEIA_SECRET_ENV_ALLOW=CONN_*,LAKE_POLARIS_TOKEN
```

- Creating or editing a connection with a reference it may not read answers
  422 on that field. Editing other fields keeps a stored reference.
- A stored reference it may not read is neither resolved nor projected into
  the Trino catalog registry, so Trino never resolves it in its own
  environment either.
- The default engine's `@baleia-secret[env:BALEIA_TRINO_PASSWORD]`, which
  Baleia stores itself, always resolves. A request cannot store that reference,
  and while a connection holds it, an edit of its URL or config is refused
  (422 on `url`): `TRINO_URL` sets that endpoint. An edit that also replaces
  the password goes through.

## Catalog registry at rest (Phase B, #200 / D4)

`trino_catalog_registry` rows can still hold **catalog-origin** resolved
secrets (values Baleia decrypts from `catalog_connections` and projects). Phase
B seals those at rest with a key **dedicated** to the registry:

```bash
BALEIA_REGISTRY_KEY=<32+ random chars>            # required to enable Phase B
BALEIA_REGISTRY_KEY_PREVIOUS=<old key>            # only during a rotation
```

- The key is **never** `JWT_SECRET` and **never** `BALEIA_ENCRYPTION_KEY`;
  startup rejects either reuse.
- Derivation: `HKDF-SHA256(ikm=BALEIA_REGISTRY_KEY, salt=nil,
  info="baleia/registry/v1", length=32)` → AES-256-GCM key. The key id is the
  first 8 hex chars of `SHA-256(derived key)`.
- A sealed value is stored as `@baleia-enc[v1:<key-id>:<base64(nonce|ct)>]`.
  Baleia seals every property listed in the projection's secret keys; external
  `@baleia-secret[...]` references and already-sealed values are left alone.
- `catalog_version` is still hashed over the **resolved** values on both sides.
  Baleia hashes the plaintext before sealing; the plugin hashes the decrypted
  values it loads, so the hashes agree. A mismatch stays an explicit
  `secret_mismatch`, never silent drift.
- Empty `BALEIA_REGISTRY_KEY` keeps Phase A (plaintext rows). Enable Phase B
  only after upgrading to a plugin release that understands `@baleia-enc[...]`,
  then uncomment `baleia.registry-key=${ENV:BALEIA_REGISTRY_KEY}` in
  `catalog-store.properties`.

**Rotation.** Set the new key as `BALEIA_REGISTRY_KEY` and the old one as
`BALEIA_REGISTRY_KEY_PREVIOUS`. Both Baleia and the plugin read with either
key and seal with the current one, so existing rows keep opening while they are
rewritten. Once every row has been re-sealed, drop `_PREVIOUS`.

