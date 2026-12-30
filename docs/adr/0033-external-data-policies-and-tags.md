# 0033. Externally governed catalogs, and column tags for data policies

- Status: Proposed
- Date: 2026-12-29
- Issues: none yet
- Extends: [0028](0028-data-policies-opa-trino.md), [0032](0032-sqe-experimental-engine.md)

## Context

[0028](0028-data-policies-opa-trino.md) gave Baleia row filters and column masks: an admin fills a
form per table, Baleia publishes signed data, and a fixed Rego package turns it into filters and
masks for Trino. Two needs are not met:

- **Organizations that already run OPA.** They have their own policies, repository and pipeline. To
  Baleia, a catalog on their Trino has no policies at all.
- **Rules about kinds of data.** "Mask every column tagged `pii`, except for the privacy team" takes
  one form entry per column today, and somebody has to remember the next column.

Facts the design must respect:

- **Baleia only knows the policies it published.** SQE applies no data policies, so Baleia leaves a
  catalog out of the SQE scope when a published revision has policies for it
  ([0032](0032-sqe-experimental-engine.md)). A catalog governed elsewhere looks unprotected and stays
  in the scope.
- **Most catalogs have no policies, on engines that enforce them.** An engine with
  `data_policies: true` serves catalogs with and without policies, and that must keep working.
- **Trino runs users as `u_<uuid>` by default** (`BALEIA_TRINO_USER_IDENTITY`). A policy written
  outside Baleia does not know those names.
- **Two catalogs may name the same warehouse.** Only their names must differ. SQE then gets the warehouse
  through one of them, the oldest unless another already holds the name, whatever the other's policies.
- **Baleia has no column tags.**

Rego written by users inside Baleia is a separate decision,
[0034](0034-custom-rego-data-policies.md). Nothing here depends on it.

## Decision

### Who governs a catalog

A catalog is in one of three states:

| State | Who writes the rules | How the state is known |
|---|---|---|
| `none` | Nobody | Neither of the other two |
| `baleia` | Baleia | The published revision has policies for the catalog |
| `external` | Another system | Stored on the catalog |

Only `external` is stored. A catalog moves between `none` and `baleia` when a revision is published
or rolled back, as today.

Each engine states what it enforces, in a new field `data_policy_enforcement`: `none`, `baleia` or
`external`. An operator's own Rego that reads Baleia's bundle (0028) is still `baleia`.

**`data_policies` stays in the API as deprecated**, and is removed in a later release that announces it:

- Reading: `true` for `baleia`, `false` for the other two.
- Writing: `true` means `baleia` and `false` means `none`. On an `external` engine, `false` changes nothing,
  because an old client that saves back what it read must not open the engine's catalogs, and `true` is
  refused.
- A request with both fields that disagree is refused.

### Which catalog may be on which engine

Can users query the catalog through the engine?

| Catalog | Engine enforces `none` | Engine enforces `baleia` | Engine enforces `external` | SQE |
|---|---|---|---|---|
| `none` | Yes | Yes | Yes, and the catalog becomes `external` | Yes |
| `baleia` | **No**, binding refused | Yes | **No**, binding refused | **No**, every query blocked |
| `external` | **No**, binding refused | **No**, binding refused | Yes | **No**, every query blocked |

- **SQE blocks at the query, not at the binding.** Baleia binds every catalog of the Polaris connection
  to SQE by itself (0032), so there is no binding to refuse. It leaves the catalog out of the signed
  scope instead, and SQE then refuses any statement that names it. The UI shows the catalog as
  unavailable on SQE and says why.
- A refusal is `data_policies_unenforced`, for a new binding, a publish, a rollback and a change of
  what an engine enforces.
- **A catalog becomes `external` when it is bound to an `external` engine**, after a confirmation that
  says so. This is refused while the catalog is also bound to an engine that would then be refused.
  A catalog created on an `external` engine starts as `external`.
- **An engine that becomes `external`** does the same to all its catalogs, in one transaction, or is
  refused as a whole.
- **Leaving `external`** takes a global admin, a confirmation and an audit event, and the catalog must
  first be off every `external` engine.
- The state holds when `BALEIA_DATA_POLICIES` is `off`. An organization with its own OPA has no reason
  to turn Baleia's policies on.

### Two catalogs on one warehouse

Policies protect data, and the data is the warehouse. A second catalog on it, in another state, would be a
way around them, on SQE and on Trino.

- **Two catalogs are on one warehouse** when the warehouse is the same and so is the connection, or the
  type and address of their connections. Letter case is ignored.
- **`external` covers all of them.** They become and stop being `external` together, under the rules above,
  and a catalog that is created on such a warehouse, or moved to it, becomes `external` too.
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

### What Baleia does with an `external` catalog

- **It shows it and does not judge it.** The catalog and the engine read "Governed outside Baleia".
  Baleia reports no health, active revision or preview, because it cannot verify them.
- **It keeps the catalog off every engine that does not enforce its policies**, SQE included.
- **It refuses policies for it.** The form is off, so two systems never claim one catalog.
- The catalog guard stays in place. It is separate from data policies.

### What the external policy must do

Trino calls the customer's OPA directly, so the customer's Rego carries the whole guarantee.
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

How the customer versions and distributes it is their choice: OPA Control Plane, their own bundles,
or files.

### Tags

- **Tags are kept in Baleia**, on tables and columns, from a list of tags each deployment defines. A
  tag that is not in the list cannot be applied or used in a policy.
- **Changing a tag changes who sees the data.** It needs the permission to manage the catalog's
  policies, stays a draft until a publish, and appears in the publish's changes.
- **The form gains masks by tag:** "columns tagged `pii`", and "columns with no tags" for a catalog that
  wants new columns hidden until somebody looks at them.
- **Baleia expands them when it builds the revision**, into the `column_masks` of each matching
  column. The bundle and the Rego of 0028 do not change.
- **A mask on the column itself wins over a mask by tag.** Masks by tag have a priority that is unique
  in the catalog, which decides between two tags on one column.
- **Masks by tag use the templates only** (null, constant, partial, `sha256`). Where a template does not
  fit the column's type, the column is `NULL`.
- **A metadata sync that finds new columns in a catalog with masks by tag builds a new revision** from
  the published policies, as a change of subjects does in 0028.

A new column is unmasked between its creation and that revision: neither the sync nor the bundle knows
it yet. The policy screen says so.

## Order of work

1. One warehouse, one set of policies. It matters today, without the rest.
2. The states, the binding rules and the SQE scope.
3. The tested starting point in Rego, and its documentation.
4. Tags and masks by tag.

## Open questions

- **Who may tag.** Is the catalog's policy manager enough, or do data owners need their own role?
- **Tags from catalog managers.** Should Baleia import tags a catalog manager already has, and which
  side wins when they differ?

## Consequences

- An organization with its own OPA can use Baleia without moving its policies, and its catalogs stay
  off engines that would ignore them.
- Baleia takes the operator's word that an `external` engine enforces anything.
- One rule covers every column of a kind, and new ones after the next sync.
- More columns get masks, and Trino refuses every write to a table with a mask (0028). The form warns
  when a mask by tag reaches a table that had none.
- The engine API has two fields for one setting until `data_policies` is removed.
- A deployment that has two catalogs on one warehouse on purpose cannot give either of them its first
  policy. A pair that already has policies keeps the gap on Trino until an admin settles it.

## Current compliance

Nothing of this is implemented. Today:

- an engine has a `data_policies` flag with two values, and a catalog has no governance state;
- the SQE scope leaves out only catalogs with policies published by Baleia;
- an operator can already point Trino at their own OPA, and Baleia does not know it;
- two catalogs may be on one warehouse, with policies on only one of them;
- there are no tags.

## Alternatives considered

- **Refusing every binding where the two states differ.** Rejected: it would refuse a catalog without
  policies on an engine that enforces Baleia's, which is the usual case, and a catalog with policies on
  SQE, where 0032 keeps the binding and blocks the queries.
- **Applying a catalog's policies to every catalog on its warehouse.** Rejected: the policies, the type checks
  and the publish belong to one catalog, and the second would need all of them again.
- **Removing `data_policies` at once.** Rejected: it breaks clients of the API for no gain.
- **Asking the operator to mark each catalog as external.** Rejected: a forgotten mark opens the catalog
  on SQE. The engine's setting decides, so there is nothing to remember per catalog.
- **Tags in the bundle, matched in Rego.** Rejected here: it changes a public contract for what an
  expansion at publish already gives. [0034](0034-custom-rego-data-policies.md) needs it and pays for
  it.
- **OPA Control Plane as Baleia's distributor.** Not now: its documentation describes no bundle signing,
  which 0028 requires, nor an equivalent of the lease. It fits external governance, where the customer
  runs it.
- **Moving the policy screens to a separate service.** Rejected: the subject map, the type checks and the
  catalog permissions all come from Baleia, so the service would depend on it for everything.
