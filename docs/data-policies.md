# Data policies

Data policies are row filters and column masks. You write them in Baleia, OPA
decides them, and Trino enforces them
([ADR 0028](adr/0028-data-policies-opa-trino.md)). This page covers how to run
them: turning them on with the Helm chart, setting them up for a Trino that
Baleia does not install, what the deployment must guarantee, and the
`/governance` screens where policies are written and published.

## What is guaranteed

- Policies apply to every statement **Trino** runs on a policied table:
  - the editor, saved queries, the semantic layer, retrievers, agents and the
    BI gateway;
  - any other client that reaches the coordinator with a user identity.
- [SQE](sqe.md) (experimental) does not apply them. Baleia leaves a catalog with
  a published policy off SQE; it stays available on Trino. With an external OPA
  it leaves every catalog off SQE.
- They do **not** apply to a path that skips Trino. Examples: Spark or
  PyIceberg reading the catalog manager directly, or a client reading the
  table files in object storage. Closing those paths is a deployment
  requirement (below).
- Policies are available only on catalogs served by Iceberg REST catalog
  managers.
- Publishing a policy does not stop another client from loading the table from
  Polaris. [ADR 0035](adr/0035-polaris-enforces-object-access.md) proposes that
  it should, and is **not implemented**: close the paths below.
- Baleia's own identities are **trusted** and never filtered: the admin
  (`BALEIA_TRINO_ADMIN_USER`) and the service user
  (`BALEIA_TRINO_SERVICE_USER`). Metadata sync, table health and maintenance
  run as them. ADR 0028 lists what each one reads.
- If OPA cannot be reached, every statement on that engine fails, including
  Baleia's own. Nothing falls back to "no policy".

## Turning them on with the Helm chart

The chart runs OPA as a sidecar of the in-chart coordinator.

```yaml
trino:
  enabled: true
  plugin:
    version: "0.11.0"        # or later: the release that ships the Rego
  dataPolicies:
    enabled: true
    publicKey: |
      -----BEGIN PUBLIC KEY-----
      ...
      -----END PUBLIC KEY-----
```

Make the signing key pair once and keep the private half in the release's
Secret:

```bash
openssl genrsa -out data-policy.pem 2048
openssl rsa -in data-policy.pem -pubout -out data-policy.pub
```

The Secret (`secrets.values`, or the keys of `existingSecret`) needs three keys:

| Key | What it is |
|---|---|
| `BALEIA_DATA_POLICY_SIGNING_KEY` | The PEM private key. The API and worker sign every bundle with it. |
| `BALEIA_OPA_TOKEN` | The bearer token OPA uses to fetch the bundle and report its status, 16 or more characters. `secrets.create` generates it once. |
| `BALEIA_DEFAULT_ENGINE_ID` | A UUID the coordinator's OPA reports its status under. Baleia records those reports on the default Trino engine, so it is not the engine's id and nobody needs to look one up. `secrets.create` generates it once; with `existingSecret`, put any fresh UUID there. It must not be the id of another engine. |

With data policies on, the chart:

- sets `BALEIA_DATA_POLICIES=opa` on the API and worker;
- copies the release's `opa/` directory (the Rego bundle and Trino's OPA
  properties) into a volume that Trino and OPA mount read-only. A plugin
  release without that directory stops the pod;
- adds OPA as the third entry of `access-control.config-files`, after the
  base rules and the catalog guard;
- runs OPA with its decision API on `127.0.0.1:8181` only, and `/health` and
  `/metrics` on the diagnostic port (`8282`);
- keeps OPA's last bundle on a small volume (`persistence`), so a restarted
  coordinator comes back with its policies while the API is down. The
  coordinator then rolls with `Recreate`.

### First start

The coordinator is ready only once OPA has activated a bundle
(`/health?bundles=true`), so no query reaches a coordinator without its
policies. When nothing has been published yet, the API publishes an initial
revision without policies at startup, and the worker publishes it too if that
first attempt fails. Until the first policy is published nobody is filtered,
as before data policies were on.

### Turning them on in an existing release

Nothing in the database changes: the default engine keeps its id, its
catalogs and its history.

Use `--reset-then-reuse-values` (Helm 3.14 or later): it takes the new chart's
defaults, which the OPA settings need, and keeps the release's own values.
`--reuse-values` would keep the old defaults, and the chart would fail to
render. The release keeps the plugin release it runs, so select one that ships
the OPA policy (0.11.0 or later). With `trino.plugin.image`, select the image
of that release too.

```bash
helm upgrade baleia ./deploy/helm/baleia --reset-then-reuse-values \
  --set-string trino.plugin.version=0.11.0 \
  --set trino.dataPolicies.enabled=true \
  --set-file trino.dataPolicies.publicKey=data-policy.pub \
  --set-file secrets.values.BALEIA_DATA_POLICY_SIGNING_KEY=data-policy.pem
```

With `existingSecret`, add the three keys to that Secret instead. The API and
the worker read the signing key and the OPA token at start: with
`secrets.create` a change to either rolls them; with `existingSecret`, restart
them after you change one.

### Marking the engine

Policies can only target catalogs bound to engines that state they enforce
them. After the upgrade, turn the flag on for the default engine:
`PATCH /api/v1/engines/{id}` with `{"data_policies": true}`, or the
**Settings** tab of the engine (**Engines**, the engine, **Settings**,
**Data policies**), shown for a Trino engine to whoever may update it.

The flag only **states** that the engine enforces policies. It does not
configure the engine: its OPA access control must already run Baleia's Rego, or
the policies are not applied and the data comes back unfiltered. The UI asks for
confirmation and lists these consequences. Stopping is refused with
`data_policies_unenforced` while a catalog bound to the engine has data
policies; remove its policies, or its binding to the engine, first.

For someone who can manage data policies, the tab also shows the engine's
reported state: healthy or not, why, the active revision and when OPA last
reported. The same state is on the Governance page.

### Where the bundles are stored

Signed bundles are written under `data-policies/bundles/` in `S3_BUCKET`. To keep the credential of
the query results away from them, set `BALEIA_DATA_POLICY_S3_BUCKET`, `_ACCESS_KEY` and
`_SECRET_KEY` (and `_ENDPOINT`, `_REGION`, `_USE_SSL` for a store of its own) on the API and the
worker; unset ones fall back to `S3_*`. Create the bucket first. The permissions are in
[Storage credentials](operations.md#storage-credentials).

With any of these set, bundles are written to the new store only. A bundle the new store does not
have is still read from `S3_BUCKET`, so OPA keeps getting the published one until the next
revision, which a publish or a lease renewal writes to the new store. Any other error, a refused
credential included, is not hidden that way: the bundle request fails. OPA verifies every bundle's
signature, so what is read from the old location cannot inject a policy Baleia did not sign.

- Keep read access to `data-policies/bundles/` on the results credential until a revision newer
  than the change is published.
- While the API and worker pods roll out, a replica without the setting cannot serve a revision
  that a configured one has just published; OPA retries and keeps its last bundle.
- Before removing the settings, copy `data-policies/bundles/` back to `S3_BUCKET`.

## Writing and publishing policies

Policies live under **Governance** (`/governance`), shown to global admins and
to whoever can create connections:

- **By object** lists one catalog's policies per table. You see this page
  only for catalogs whose connection you own, unless you are a global admin.
  - Add a row filter (permissive or restrictive) or a column mask, and edit
    or delete one. Saving checks the expression and keeps it as a draft.
  - **Publish** builds a signed revision. Before you confirm it lists what the
    publish changes for this catalog: each policy added, removed or changed,
    with the fields that differ, the subjects by name and both expressions.
    The publish makes exactly the changes you read: if the draft changed
    meanwhile, it is refused and the changes are read again. A refused publish
    lists every reason, such as an invalid policy, two masks with one priority,
    or a trusted-owned DEFINER view.
  - For each table, the page also shows what writes do (Trino 484's rules),
    the `SECURITY DEFINER` views over it and whose policies they apply, and
    the revision each engine runs.
  - Mask templates (null, constant, partial, `sha256`) only fill in the
    expression. An unsalted `sha256` of low-cardinality values can be
    reversed.
- **By subject** previews what is filtered and masked for one user, team,
  identity-provider group, service account or everyone, per catalog you manage
  ([ADR 0031](adr/0031-data-policy-preview.md)).
  - It shows the **draft** (what publishing now would put in force) beside what is
    **published**, and says whether they differ. Enabled policies a publish would
    leave out because they are not valid are listed as left out.
  - It is computed from the policies alone, the way the engine applies them
    (permissive filters OR-ed, restrictive ones AND-ed, default deny, the highest
    priority mask): the same cases run against the real Rego in CI. **It reads no
    data**: no rows, counts or values, and nothing runs as the subject. Managing a
    policy does not give access to the data it protects, so there is no data preview.
  - For a user, it includes their teams. Their identity-provider groups are not
    read, so none is assumed; tick the groups the policies name to see the result
    "as if" they were members.
  - Each preview is recorded in the audit trail as `data_policy.preview`, with the
    subject and the assumed groups.
  - The API is `POST /catalogs/{id}/data-policies/preview`.
- **Revisions** (global admins) lists published revisions with who made them
  (re-issues and subject updates are made by Baleia itself), their lease, and
  each engine's health and active revision.
  - **View** opens a revision's policies by catalog, and compares it with the
    published revision or with another one.
  - **Roll back** first lists every catalog and policy the rollback would change,
    each catalog under the names it has today, and rolls back exactly that. If
    what is published changed meanwhile, nothing is done and the changes are read
    again.
  - These views span every catalog, so they stay with global admins. A catalog
    manager sees only their own catalog's changes, in the publish dialog.
  - The API offers the same reads: `GET /catalogs/{id}/data-policies/changes`,
    `GET /data-policies/revisions/{id}`, `/changes?against=` and `/rollback-preview`.
    Send the `review` they return to publish or roll back. A request without one
    publishes or rolls back whatever is current.

Each page also states the guarantee's scope, the side-door requirement, and
when each subject attribute reaches the engines.

## Column tags

The tags of a table's columns live in the table's own metadata, not in Baleia:
the Iceberg property `tag.column.<column id>` holds a column's tags as a
comma-separated list of short lowercase names (`pii,contact`). The metadata
sync reads them and the metadata view shows each column's tags; a value Baleia
cannot read is shown as an error on the table and left out of the bundle.
Columns are keyed by id, so a rename keeps their tags.

- **Who may write them.** Whoever may change the table's properties in the
  catalog may change its tags. Baleia writes them through the catalog's
  Iceberg REST commit, as the connection's credential, and the API
  (`PUT /catalogs/{id}/tables/{schema}/{table}/column-tags`) is open only to
  whoever manages the catalog's policies. A connection set to per-user
  identity authorizes each user with their own token, so Baleia refuses the
  write there. The write is a commit with optimistic-concurrency requirements:
  it asserts the schema id and the table's UUID it read, so a concurrent change
  of the schema, or a table dropped and recreated, is refused and re-applied
  over the new state. The requirements cannot detect a concurrent edit to the
  *same* tag property — the interval between reading the table and committing —
  so whoever writes a column's tags last wins for that column. Removing `pii`
  from a column shows it to its readers after the next re-issue of the policies
  (every 5 minutes); a change made by another tool also waits for the next
  metadata sync. A mask on the column itself does not depend on tags.
- **In the bundle.** Each catalog's hosted Rego reads the tags as `data.tags`
  ([ADR 0033](adr/0033-external-data-policies-and-tags.md)); a change of tags
  builds a new revision with the `tags` reason.

### Masks by tag

A column mask can target a tag instead of one column: every column of the
catalog that carries the tag is masked, and a mask with no tag covers every
column with no tags (so new columns stay hidden until somebody looks at them).
A mask by tag uses the templates only (`null_value`, `constant`, `partial`,
`sha256`); its expression is generated for each matching column.

- **A mask on the column itself wins over a mask by tag for the subjects it
  applies to**; the mask by tag still covers the other subjects. Masks by tag
  have a priority that is unique in the catalog, which decides between two tags
  on one column.
- Baleia expands the masks by tag into the `column_masks` of each matching
  column when it builds a revision, so the bundle and the Rego are the same as
  for a mask on a column.
- **A template that does not fit the column's type gives `NULL`**: the
  constant, partial and `sha256` templates are for character columns.
- **A metadata sync that adds a column or a tag builds a new revision** from the
  published policies (reason `tags`) on the next re-issue, without a publish. A
  new column is unmasked between its creation and that revision. When that
  revision puts a new table under policy, the SECURITY DEFINER view check runs
  as it does on a publish, and the re-issue is refused while a trusted-owned
  view reads the table.
- A mask by tag and a column mask cannot share a name in the catalog, because
  the expanded masks carry the mask by tag's name.
- Trino refuses every write to a table with a mask while the mask applies to
  the writer (ADR 0028); a mask by tag can reach a table that had none before.

## An external Trino

For a Trino that Baleia does not install, the operator deploys OPA and the
plugin configuration.

With the Helm chart, set `config.BALEIA_DATA_POLICIES=opa`, leave
`trino.dataPolicies.enabled` off, and give the API and worker the signing key
and the token that your OPA sends:

```bash
openssl rand -hex 32 > opa-token
helm upgrade baleia ./deploy/helm/baleia --reset-then-reuse-values \
  --set config.BALEIA_DATA_POLICIES=opa \
  --set-file secrets.values.BALEIA_DATA_POLICY_SIGNING_KEY=data-policy.pem \
  --set secrets.values.BALEIA_OPA_TOKEN="$(cat opa-token)"
```

With `secrets.create` both values are required, and a change to either rolls the
API and worker. With `existingSecret`, add the two keys to that Secret and
restart them after you change one.
`config.BALEIA_DATA_POLICY_SIGNING_KEY` may name the key with an
[`@baleia-secret` reference](secrets.md) instead.

For OPA itself, take the files from the `opa/` directory of the
`+trino484` plugin release tarball, which its `.sha256` covers:

| File | Use |
|---|---|
| `opa/baleia-opa-policy.tar.gz` | The Rego, as an OPA bundle. Load it as a local bundle. Its manifest revision is the digest Baleia expects (`opa/REVISION`). |
| `opa/opa-access-control.properties` | Trino's OPA access control with all five policy URIs. List it last in `access-control.config-files`. Trino reads an unset row-filter or mask URI as "no filter" or "no mask", so keep all five. |

OPA's configuration, with your engine's id from `GET /api/v1/engines`:

```yaml
services:
  baleia:
    url: https://baleia.example.com/opa/
    credentials:
      bearer:
        token_path: /var/run/baleia-opa/token   # BALEIA_OPA_TOKEN
labels:
  baleia_engine_id: <engine id>
bundles:
  baleia:
    service: baleia
    resource: bundles/baleia.tar.gz
    persist: true
    signing:
      keyid: baleia
  policy:
    resource: file:///policy/policy.tar.gz
keys:
  baleia:
    algorithm: RS256
    key: |
      <the PEM public key>
persistence_directory: /var/opa
status:
  service: baleia
```

Run OPA next to the coordinator:
`opa run --server --addr=127.0.0.1:8181 --diagnostic-addr=0.0.0.0:8282
--config-file=config.yaml trusted.json`. Here `trusted.json` holds the
identities that are never filtered, normally the guard's admin and service
users:

```json
{"baleia_deployment": {"trusted_identities": ["baleia_admin", "baleia"]}}
```

Provide the same readiness gate: no client traffic to the coordinator until
OPA's `GET /health?bundles=true` answers 200. Workers need no OPA, because
filters and masks are resolved while the query is planned on the coordinator.

An operator may also run their own Rego that reads the same bundle. In that
case, set `BALEIA_DATA_POLICY_REGO_DIGEST` to its manifest revision, so that
Baleia does not report the engine as unhealthy (`data_policy_digest_mismatch`).

If your organization already runs OPA with its own policies and data, start from
[Your own OPA](external-opa.md) instead.

## The customer's own OPA

A deployment can let the customer's own OPA govern instead of Baleia's
([ADR 0033](adr/0033-external-data-policies-and-tags.md)). Set
`BALEIA_DATA_POLICIES=external`; the Helm chart passes it through, runs no OPA
sidecar, and needs no signing key or OPA token:

- Baleia's own policy screens are **read-only**: policies already written are
  kept, but creating, editing, deleting, publishing and rolling back them is
  refused with `409 data_policies_external`. The preview stays available, and
  the mode is reported as `mode: external` on the data policy status and list.
- **Every catalog is withheld** from engines that do not ask the OPA: SQE, and
  Trino engines whose `data_policies` flag is off. Their bindings stay, and a
  query on a withheld catalog fails with `data_policies_unenforced`.
- A Trino engine asks the external OPA when its `data_policies` flag is on; how
  the customer organizes and distributes their Rego is theirs to decide.
- The checks on a running external OPA and the release of a catalog for engines
  that do not ask it are recorded in ADR 0033 and tracked as separate issues.

## Hosted Rego

Besides the form, a catalog can carry its own Rego in the engine's contract
([ADR 0034](adr/0034-custom-rego-data-policies.md)), in package
`catalogs.<catalog>`:

- `GET`/`PUT /catalogs/{id}/data-policies/rego` save the Rego and its tests and
  return the worker's check: OPA's strict compile, the tests next to the policy,
  and Baleia's check that the test user gets a row filter or a column mask on
  the protected table (a wrong-shape answer closes).
- The check runs in the worker against the OPA validator service, its own pod
  in the chart; no Baleia process links OPA or runs its CLI. A policy that never
  ends is stopped by the timeout and refused with that reason.
- Publishing the Rego replaces the catalog's form policies and raises the
  bundle to `format_version` 2; an engine with an older plugin release denies
  it rather than ignoring the Rego. The adapter dispatches by catalog, so a
  policy in one catalog answers nothing in another, even for tables of the same
  name. Trusted identities never reach the Rego.
- The Rego reads tags as `data.tags` and the subject map from the bundle; the
  policy may define `allow` (optional, can only deny), `rowFilters` and
  `columnMask` (Trino's contract). It must not define `batch` or
  `batchColumnMasks`: Baleia answers Trino's batch requests from `columnMask`.

## Stored results

A query's rows are stored as the engine returned them, so they carry the filters
and masks of the moment it ran. Only who ran the query reads them
([workbench](guides/workbench.md#results)), and only while the policies still do
the same to that person:

- Before each statement runs, the worker records a digest of what the policies
  do to its runner: the row filters and column masks that apply to them, taken
  from the revision the engine's OPA last reported active. Policy names and
  changes that concern other people do not change it, so a re-issue keeps every
  result readable.
- Each read compares it with the published revision. A new, changed or removed
  filter or mask that concerns the runner, including through their teams and
  groups, refuses the read with `results_policy_changed`. When no policy applies
  to them anymore, the rows are served.
- On an engine that applies policies, results of a federated engine are
  compared over every catalog, since a query joins across them, and results of
  a direct engine over its own catalog only.
- A federated engine that applies no data policy, such as [SQE](sqe.md) or a
  Trino with them off, has no effect to record. The worker records instead the
  catalogs the run could reach, and a read is refused only when a policy of one
  of those applies to the runner now. On SQE they are the workspace's catalogs
  on the engine. On any other engine they are every catalog bound to it, since
  Baleia cannot verify that the engine's catalog guard holds a run to the
  workspace. Catalogs withheld from the engine for their policies are left
  out, so running a query again, without the catalog that gained a policy,
  gives a result that can be read.
- Nothing is recorded when the engine that applies policies has not reported a
  revision, when the revision it reports does not yet match the published one
  for the runner, when the worker cannot read the policies or the catalogs, and
  for results stored before this was recorded. Those results are refused to
  anyone a policy applies to on any catalog (their own catalog alone, on a
  direct engine). Running the query again helps once the cause is gone.
- With `BALEIA_DATA_POLICIES=external` the comparison is off: Baleia does not
  know the external OPA's rules, so it neither records a digest nor refuses a
  stored result.

What this does **not** detect, so a stored result can outlive it:

- a grant or role changed in the catalog manager or in the engine;
- a change in the data of a mapping table that a filter or mask expression
  reads;
- a change to the data or the definition of a table or view;
- a Trino without the catalog guard that reads a catalog withheld from it, or
  one with no binding in Baleia;
- an engine with several OPA instances, or one that activates a revision and
  stops reporting, running a statement under a revision Baleia was not told of.

## Deployment requirements

Data policies hold only if the deployment closes the paths around Trino:

- **No end-user path to the coordinator** except through Baleia (the editor
  and the BI gateway). The chart's NetworkPolicy admits only the API and the
  worker, on a CNI that enforces it.
- **No end-user path to the catalog manager or to the storage of restricted
  tables.** A user who can load a table from Polaris, or read its files from
  object storage, reads every row. With per-user catalog identity
  ([ADR 0015](adr/0015-per-user-catalog-identity.md)), the network is what
  keeps a user's own token away from the catalog manager.
- **The cluster's RBAC is the trust boundary.** Only the deployment pipeline
  and operators may write ConfigMaps, Secrets, Deployments and pods in the
  release's namespace. The Baleia and Trino service accounts may not. Anyone
  who can change the coordinator's pod spec can remove OPA from it.
- **Admission and audit.** Require images pinned by digest (Kyverno,
  Gatekeeper or similar), and keep the cluster audit log of writes to these
  objects. The security ConfigMaps are immutable and named by a content hash,
  so every change is a new object.
- **A catalog with policies is alone on its warehouse.** Policies belong to a
  catalog, so a second catalog on the same warehouse would read the same data
  without them. Two catalogs are on one warehouse when the warehouse is the
  same and so is the connection, or the type and address of their connections.
  Letter case is ignored, and so is a Polaris realm. A Polaris catalog is
  [registered once](operations.md#registering-a-polaris-catalog-once) with or
  without policies, so the rule here matters for the other kinds of connection
  and for two realms of one Polaris server.
  - Refused: the first publish (or rollback) that gives a catalog policies
    while another one is on its warehouse; and, once a catalog has published
    policies, creating or enabling a second catalog there, changing a
    catalog's warehouse to it, or changing a connection's address or
    warehouse to it. The refusal names the other catalog. Drafts do not count.
  - A removed catalog with published policies still holds its warehouse, until
    the removal of its policies is published.
  - Catalogs that already shared a warehouse, with policies on one of them,
    keep working, and their policies can still be published and rolled back.
    The policy screen, the publish and the rollback warn about the pair.
    SQE leaves out the catalog without policies; on Trino it still reads the
    data unfiltered. To settle the pair, remove one of the two catalogs. If the
    one you remove has published policies, publish their removal first.
  - Baleia compares addresses, not servers. One server reached under two
    addresses, such as two host names, counts as two warehouses, so give each
    server one address.

## Known limits

- **Writes.** Trino 484 refuses `UPDATE` and `MERGE` on a table with a row
  filter, and every write on a table with a mask. ADR 0028 lists what the
  `writes` field of a policy allows.
- **Views.** A `SECURITY INVOKER` view applies each reader's policies. A
  `SECURITY DEFINER` view applies its owner's: one owned by a trusted identity
  over a policied table makes the publish fail, and one owned by an ordinary
  user cannot be read at all, because Trino runs it without the reader's
  credentials. The SQL editor therefore creates views as `SECURITY INVOKER`
  unless the statement names a mode ([workbench](guides/workbench.md#run)).
  A view that has SQL only for other engines, such as Spark, does not affect
  a publish: Trino does not run it.
- **Revision changes during a statement.** Trino asks OPA separately for the
  access check, the row filters and the masks of one statement. A statement
  analyzed while a new revision activates can take its filters from one
  revision and its masks from the other (#1149). Only a publish, a re-issue or
  a rollback activates a revision. To keep that mix from being looser than
  both revisions for any table, make every change to a table's row filters
  and masks in one publish go the same way: all narrowing, or all widening.
  - A change that narrows one part and widens the other takes two publishes,
    the narrowing part first (for example, add the mask, then widen the
    filter).
  - A change where each part shows something the other hides (from US rows
    with names visible to EU rows with salaries visible) first goes to a
    revision no looser than the stricter of the two endpoints: only the rows
    both filters allow, with every column masked by a mask at least as
    restrictive as both endpoints' masks (a null mask, when one endpoint uses
    it). Then publish the target.
  - Publish each next step only after every engine shows the previous
    revision active. OPA fetches only the newest bundle when it polls, so two
    publishes inside one poll interval skip the revision in between.
  - A rollback follows the same rules, one step at a time. A rollback straight
    across a split change narrows one part and widens the other at once.
  - A statement that joins several tables can still take one table's filters
    from one revision and another's from the other. Each table then returns
    only rows one of the revisions shows it, the same a reader gets by reading
    each table before and after the change.
  - A statement that stays in analysis while two publishes activate can read
    the filters of one revision and the masks of a later one, even when each
    step follows these rules. Baleia does not drain analyses in flight before
    it activates a revision, and the active revision each engine reports is
    only the latest. The window is as long as the statement's analysis, so
    keep long statements out of the minutes around a policy change.
- **Other catalog types.** The Rego denies the metadata tables that carry
  values (`$files`, `$partitions` and others) and `table_changes` on policied
  tables. Allowing policies on another catalog type, such as one with
  materialized views (`$materialized_view_storage`), means reviewing those
  side doors again.
