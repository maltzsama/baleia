# 0033. An external OPA in place of Baleia's, and column tags for data policies

- Status: Proposed
- Date: 2026-12-30
- Issues: #1561
- Extends: [0028](0028-data-policies-opa-trino.md), [0032](0032-sqe-experimental-engine.md)
- Extended by: [0035](0035-polaris-enforces-object-access.md)

## Context

[0028](0028-data-policies-opa-trino.md) gave Baleia row filters and column masks: an admin fills a
form per table, Baleia publishes signed data, and a fixed Rego package turns it into filters and
masks for Trino. Two needs are not met:

- **Organizations that already run OPA.** They have their own policies, repository and pipeline, and
  want Trino to ask their OPA, not Baleia's.
- **Rules about kinds of data.** "Mask every column tagged `pii`, except for the privacy team" takes
  one form entry per column today, and somebody has to remember the next column.

Facts the design must respect:

- **One deployment is one organization.** Baleia has no tenants, so it needs one policy service, not one
  per catalog.
- **SQE asks no OPA.** Baleia keeps a catalog with published policies out of the SQE scope
  ([0032](0032-sqe-experimental-engine.md)). It does not know which catalogs an external OPA protects.
- **Trino runs users as `u_<uuid>` by default** (`BALEIA_TRINO_USER_IDENTITY`). A policy written
  outside Baleia does not know those names.
- **Two catalogs may name the same warehouse.** Only their names must differ. SQE then gets the warehouse
  through one of them, the oldest unless another already holds the name, whatever the other's policies.
- **Iceberg has no field for tags.** A table has properties, which any client that may change the table can
  set and remove, and every column has an id that a rename does not change. The metadata sync already
  receives both from the catalog.

Rego written by users inside Baleia is a separate decision,
[0034](0034-custom-rego-data-policies.md). Nothing here depends on it.

## Decision

### One OPA per deployment: Baleia's or the customer's

`BALEIA_DATA_POLICIES` gains a third value:

| Value | Who writes the rules | What Baleia does |
|---|---|---|
| `off` (default) | Nobody | Nothing |
| `opa` | Baleia's admins | Publishes, distributes and checks the policies (0028) |
| `external` | The customer, in their own OPA | Checks that OPA, and keeps catalogs off engines that do not ask it |

- **It is one or the other**, for the whole deployment.
- **An engine's `data_policies` flag keeps its meaning:** the engine asks the deployment's OPA. In
  `external` that is the customer's. The engine API does not change.
- **In `external`, Baleia's policy screens are read-only.** Policies already written are kept but not
  published or re-issued, and the screen says who governs the data.
- **How the customer organizes and distributes their Rego is theirs to decide.**
- **That OPA may also be the authorizer of Polaris** ([0035](0035-polaris-enforces-object-access.md)), with the
  customer's rules. Baleia documents it and checks only Trino's side.

### Engines that do not ask the external OPA

SQE never asks OPA, and a Trino engine may have `data_policies: false`. In `external`:

- **Every catalog is withheld from those engines by default**, as a catalog with policies is from SQE
  today: the binding stays, the catalog is left out of the scope, and a query fails with
  `data_policies_unenforced`.
- **A global admin may release a catalog for them**, after a confirmation that its rows and columns will be
  read unfiltered. The release and its withdrawal are audit events.
- **A release covers the warehouse.** It names the other catalogs on the same one and applies to all. It does
  not follow a catalog to another warehouse: changing the catalog's warehouse, or the address of its
  connection, withdraws the release with an audit event, and the new one needs its own confirmation.
- This is about catalogs that Trino serves. A direct engine's own database never went through OPA.

### Baleia checks the external OPA

The customer's Rego carries the whole guarantee, so Baleia looks for the mistakes it knows. It does so in
two places, with the same checks.

**The running OPA.** An admin sets its address and, if it needs one, a token, plus a test user and a table
the policy protects. Baleia sends the questions Trino would send and reads the answers. It reads no data:

| Check | Expected |
|---|---|
| Each of the five endpoints of Trino's OPA plugin | Answers with the right type |
| A user name that does not exist | Denied |
| The test user, on an ordinary query | Allowed |
| The test user asks to impersonate a trusted identity | Denied |
| The test user reads `$files` of the protected table, or calls `table_changes` on it | Denied |
| The test user reads the protected table | Gets a filter or a mask |
| Baleia's trusted identities read the protected table | Allowed, with no filter and no mask |

- They run on demand and on a schedule. A failure is shown on the engine and in the "needs attention" list.
- **A failed check does not stop queries.** Baleia is not in the path between Trino and that OPA, and a
  network failure between the two would stop every query.
- **An OPA that Baleia cannot reach is shown as not verified**, never as healthy. This is the normal state
  of a sidecar that listens on the loopback address only. The setup can be saved like that, after a
  confirmation, and the command below can ask the running OPA from inside its pod.

**The files, before they are deployed.** A command, `policy-check`, runs `opa check --strict` and the
checks above on a folder of Rego and data, for the customer's CI. Given an address instead of a folder, it
asks a running OPA. It needs no running Baleia.

Both find known mistakes in security. Neither can say that a rule is the right one for the business.

### What the external policy must do

Baleia documents these rules and publishes a tested starting point:

- **Let Baleia's trusted identities through unfiltered.** Sync, table health and maintenance run as
  them, and a filtered rewrite would drop rows.
- **Know the names Trino sends.** Either Baleia runs with `BALEIA_TRINO_USER_IDENTITY=email`, or the
  customer maps `u_<uuid>` to their people. The setting covers the whole deployment.
- **Deny identities it does not know**, and deny everyone while its own data is missing.
- **Deny `ImpersonateUser` to everyone but the trusted identities.** Otherwise a user could become one of
  them.
- **Mask what the data does not list.** The example expects an entry for every column, with an empty list
  for one that has no tags, so that a new column is hidden until the data knows it. It leaves Trino's own
  hidden columns, such as `$path`, unmasked, because a mask on them blocks writes; `$path` and `$partition`
  can show partition values.
- **Close the side doors of 0028**, such as `$files` and `table_changes`.
- **Answer all five endpoints of Trino's OPA plugin.** Trino reads a missing filter or mask as "none".

The starting point, without the `batch` and single-column endpoints:

```rego
package acme.trino

import rego.v1

user := input.context.identity.user

trusted if user in data.acme.trusted

in_group(name) if name in data.acme.groups[user]

default allow := false

allow if trusted

# Missing data would mean missing masks, so nobody gets in without it.
allow if {
	is_object(data.acme.tags)
	user in object.keys(data.acme.groups)
	input.action.operation != "ImpersonateUser"
	not side_door
}

side_door if {
	parts := split(input.action.resource.table.tableName, "$")
	parts[1] in {"files", "entries", "all_files", "all_entries", "partitions", "manifests", "all_manifests"}
}

side_door if input.action.resource.function.functionName == "table_changes"

row_filters contains {"expression": "region = 'BR'"} if {
	not trusted
	table := input.action.resource.table
	[table.catalogName, table.schemaName, table.tableName] == ["lake", "sales", "orders"]
	not in_group("global-sales")
}

tags(column) := data.acme.tags[column.catalogName][column.schemaName][column.tableName][column.columnName]

masked(column) if {
	"pii" in tags(column)
	not in_group("privacy")
}

# A column the data does not list, for every group, except Trino's own hidden ones.
masked(column) if {
	not tags(column)
	not startswith(column.columnName, "$")
}

batch_column_masks contains {"index": i, "viewExpression": {"expression": "NULL"}} if {
	not trusted
	some i, resource in input.action.filterResources
	masked(resource.column)
}
```

### Two catalogs on one warehouse

Policies protect data, and the data is the warehouse. A second catalog on it would be a way around the
policies of the first, on SQE and on Trino. This is about one physical table under two names. Tables that
only share a name, in different warehouses, have nothing to do with each other, and a policy for one never
applies to the other.

- **Two catalogs are on one warehouse** when the warehouse is the same and so is the connection, or the
  type and address of their connections. Letter case is ignored.
- **A catalog with Baleia's policies is alone on its warehouse.** Publishing its first policy is refused
  while another catalog is on it. So is every change that would put a second one there: creating a catalog,
  changing a catalog's warehouse, or changing the address of a connection. The refusal names the other
  catalog.
- **Pairs that already have policies** when this is released keep working. The catalog without policies is
  left out of the SQE scope, and the policy screen shows the pair. Publishing, rolling back and re-issuing are
  not refused, only warned about: refusing them would stop an admin from tightening a policy in an
  emergency. On Trino the other catalog still reads the data unfiltered until an admin settles the pair,
  and the warning says so.
- **Baleia compares addresses, not servers.** One Polaris reached under two host names is two warehouses to
  it. The documentation says so, next to the side doors of 0028.

### Tags live in the table's metadata

**The table's own properties are the only source of its tags.** Baleia has no list of tags of its own. It
reads them with the metadata sync, and what its screens write goes to the same place.

| Property | Value |
|---|---|
| `baleia.tags` | The table's tags: `regional,shared` |
| `baleia.tags.column.<column id>` | A column's tags: `pii` |

- **Columns go by id**, so a rename keeps the tags. Only top-level columns of Iceberg tables have them.
- **Any tool may write them**, through the catalog. Baleia writes them as the signed-in user, so the catalog
  manager decides whether that person may change the table. Where a connection has no per-user identity, it
  writes with the connection's credential, and only for whoever manages the catalog's policies.
- **A tag is a short lowercase name.** Baleia ignores a value it cannot read, and shows it as an error on
  the table.
- **The known tags are those found on tables.** The form suggests them, and warns about a policy for a tag
  that no table has, which is usually a typo.

### A tag can hide at once, but shows only after approval

Whoever may change a table may change its tags. Without a second step, removing `pii`, or adding a tag that
a rule treats as public, would show the data.

- **Baleia keeps the tags last approved for each table** with the published policies. This is a record of a
  decision, not a second source: the table still says what its tags are.
- **Until a change is approved, a reader gets the stricter result of the two sets of tags.** Filters of both
  apply. A column masked by only one stays masked, and one with two different masks is `NULL`. A change that
  only hides more therefore works from the next sync, and one that would show more waits.
- **Who approves:** whoever manages the catalog's policies. A change they make in Baleia is approved with it.
- **A new table starts with no approved tags.**
- **A table that is replaced or dropped and created again under the same name** keeps the approved tags of
  the columns whose names it still has, until the change is approved. A pipeline that rebuilds its tables
  writes the tags again, and nothing waits.

### Masks by tag in the form

- **The form gains masks by tag:** "columns tagged `pii`", and "columns with no tags" for a catalog that
  wants new columns hidden until somebody looks at them.
- **Baleia expands them when it builds the revision**, into the `column_masks` of each matching
  column. The bundle and the Rego of 0028 do not change.
- **A mask on the column itself wins over a mask by tag.** Masks by tag have a priority that is unique
  in the catalog, which decides between two tags on one column.
- **Masks by tag use the templates only** (null, constant, partial, `sha256`). Where a template does not
  fit the column's type, the column is `NULL`.
- **A metadata sync that finds new columns or tags builds a new revision** from the published policies, as a
  change of subjects does in 0028.

A new column is unmasked between its creation and that revision: neither the sync nor the bundle knows
it yet. The policy screen says so.

## Order of work

1. One warehouse, one set of policies. It matters today, without the rest.
2. The `external` value, the withheld catalogs and their release.
3. The tested starting point in Rego, the checks on a running OPA, and the command.
4. Tags in the metadata, their approval, and masks by tag.

## Open questions

- **Polaris is designing tags of its own** ([apache/polaris#5366](https://github.com/apache/polaris/pull/5366)),
  kept in the catalog and not in the table. If they ship, should Baleia read them as well, and which side wins?

## Consequences

- An organization with its own OPA can use Baleia without moving its policies.
- With an external OPA, SQE serves nothing until an admin releases catalogs for it.
- Baleia finds known mistakes in an external policy, and takes the operator's word for the rest: that Trino
  asks that OPA, and that the rules are right.
- Tags travel with the table and are visible to every tool that reads its metadata.
- Every tag change is a commit on the table, and Baleia, which only reads tables through the catalog today,
  learns to write one.
- Somebody has to approve tag changes that show more data. A new table that a rule opens by tag stays hidden
  until then.
- One rule covers every column of a kind, and new ones after the next sync.
- More columns get masks, and Trino refuses every write to a table with a mask (0028). The form warns
  when a mask by tag reaches a table that had none.
- A deployment that has two catalogs on one warehouse on purpose cannot give either of them its first
  policy. A pair that already has policies keeps the gap on Trino until an admin settles it.

## Current compliance

Only the rule in "Two catalogs on one warehouse" is implemented. Today:

- `BALEIA_DATA_POLICIES` is `off` or `opa`;
- the SQE scope leaves out only catalogs with policies published by Baleia, and those on the same warehouse;
- an operator can already point Trino at their own OPA, and Baleia does not know it;
- a catalog with published policies is kept alone on its warehouse (#1562). A pair that already had policies
  stays: SQE leaves out the catalog without them too, and the policy screen, the publish and the rollback warn
  about it (#1563);
- the metadata sync reads a table's properties and drops the ids of its columns, and nothing reads tags.

## Alternatives considered

- **External governance per catalog**, with Baleia's OPA and the customer's side by side. Rejected: it needs a
  state on every catalog and rules for every pair of catalog and engine, for a deployment that has one
  policy service anyway.
- **Asking the operator to mark the catalogs the external OPA protects.** Rejected: a forgotten mark opens the
  catalog on SQE. A forgotten release only keeps it closed.
- **Trusting the external OPA without checks.** Rejected: the mistakes above are easy to make and silent.
- **Stopping queries when a check fails.** Rejected: a network failure between Baleia and that OPA would stop
  every query, though Trino still enforces the policies.
- **Tags in Baleia's database.** Rejected: a second source for something that belongs to the table, invisible to
  other tools and lost when the table is registered elsewhere.
- **Tags keyed by column name.** Rejected: a rename would drop them.
- **Every tag change takes effect at once.** Rejected: permission to change a table would become permission to
  unmask it.
- **Every tag change waits for approval.** Rejected: a column just tagged `pii` would stay readable until
  somebody looks.
- **Applying a catalog's policies to every catalog on its warehouse.** Rejected: the policies, the type checks
  and the publish belong to one catalog, and the second would need all of them again.
- **Tags in the bundle, matched in Rego.** Rejected here: it changes a public contract for what an
  expansion at publish already gives. [0034](0034-custom-rego-data-policies.md) needs it and pays for
  it.
- **OPA Control Plane as Baleia's distributor.** Not now: its documentation describes no bundle signing,
  which 0028 requires, nor an equivalent of the lease. It fits an external OPA, where the customer
  runs it.
- **Moving the policy screens to a separate service.** Rejected: the subject map, the type checks and the
  catalog permissions all come from Baleia, so the service would depend on it for everything.
