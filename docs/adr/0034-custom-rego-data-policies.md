# 0034. Custom Rego for data policies

- Status: Accepted, amended by the spike in #1573 (results under "Spike results").
- Date: 2026-12-30; amended 2026-12-31
- Issues: #1561
- Extends: [0028](0028-data-policies-opa-trino.md), [0031](0031-data-policy-preview.md),
  [0033](0033-external-data-policies-and-tags.md)
- Extended by: [0035](0035-polaris-enforces-object-access.md)

## Context

Some organizations want their data policies as code, reviewed in Git, without running OPA themselves.
[0028](0028-data-policies-opa-trino.md) rejected Rego written by users "for this version: hard to
validate, review and check for conflicts". This record says what would make it safe enough.

Facts the design must respect:

- **Trino applies SQL, not Rego.** OPA returns the text of a filter or a mask. Rego chooses it.
- **Trino reads "undefined" as "no filter" and "no mask".**
- **In Rego a misspelled field is undefined, and `not` turns undefined into true.** Tried on OPA 1.22.4:
  with `rows := "all" if not regional`, a typo inside `regional` shows every row, and `opa check
  --strict` accepts it. An input schema finds the typo in a fixed field, but not in a column reached
  through `some name, column in input.table.columns`.
- **Missing data does the same without any typo.** Each of these showed every row: `not
  table_tagged("restricted")` on a new table that nobody has tagged, `not in_group("contractrs")` with the
  group's name misspelled, and `not` on an attribute the reader does not have.
- **`else` alone does not fix it.** A branch that needs an attribute the reader lacks is undefined, and
  the next branch answers.
- **A misspelled function does not compile**, and neither does one the loaded library does not have.
- **OPA activates each bundle on its own.** Rego that calls functions from another bundle fails to
  compile when it is activated first. Tried on OPA 1.22.4 with a library in the plugin's bundle and the Rego
  that uses it in Baleia's: with Baleia down, none of 8 restarts recovered, although Baleia's bundle was
  persisted. With both in one bundle, all 8 did.
- **A mask on a hidden column blocks writes.** Trino 484 leaves hidden columns out of the check only for
  `INSERT`. For `UPDATE`, `DELETE`, `MERGE` and `ALTER TABLE ... EXECUTE` a mask on `$path` counts as a mask
  on the table (measured, see "Spike results").
- **Two rules that give one key different values are an error, not undefined.** OPA fails the whole
  request.
- **The core denies every user when the bundle's `format_version` is not the one it reads.**
- **The preview is a copy of the Rego in Go** ([0031](0031-data-policy-preview.md)). A copy of rules
  that users write is not possible.

## Decision

This is for a deployment that uses Baleia's OPA (`BALEIA_DATA_POLICIES=opa`). With an external OPA (0033) the
customer's Rego goes there, and Baleia only checks it.

**Each catalog may have its own policy written in Rego.** Below, "the policy" is the Rego of one catalog: one
file or several, organized as its authors like. `baleia.core` and `baleia.trino` stay in the plugin release;
the policy is one more input to them, never their replacement.

- **A policy belongs to one catalog and never applies to another**, even when both have tables with the same
  names. Its packages are `baleia.custom.<name>` and those below it, and it defines `decision` in the first.
  The name is chosen at the first upload and unique in the deployment. It is one segment of lowercase
  letters, digits and underscores, so the packages of two catalogs never overlap, and a file with any other
  package is refused. The core asks only the policy of the table's catalog.
- **It is published in Baleia's signed revision**, together with the library it uses, under the roots
  `baleia/custom` and `baleia/lib` next to `baleia/bundle`. Rules, library and data change, expire and roll
  back together. OPA refuses a bundle that claims the core's roots.
- **A catalog without one is not affected.** It keeps its form, or no policies at all. One with a policy may
  use the form too.

### A policy reads its input through a library

Baleia ships a package, `baleia.lib`, with functions such as `table_tagged`, `column_tagged`, `in_group`,
`in_team` and `attribute`, and the values `table`, `columns` and `groups`. It only reads the input the core
gives the policy, and no upload can change it.

The policy is ordinary Rego: its own rules and functions, comparisons, comprehensions, `every`, and
OPA's built-in functions except those that reach the network, the environment, the clock or random
values. Baleia checks four rules at upload:

- **It refers only to `data.baleia.lib` and to its own packages.** `input` and other `data` are refused, the
  policy of another catalog included. A misspelled field is then a name the library does not have, the policy
  cannot read other people's entries in the subject map, and it cannot refer to the core, which would be a
  recursion that stops OPA from loading the bundle.
- **No `not` on the library**, nor on a value that comes from it through a variable, a rule or a function of
  the policy. With `names := lib.groups`, `not "contractrs" in names` is refused too: it showed every row in
  the same test. An exception to a rule is an earlier branch of an `else` chain. `not` on anything else is
  allowed.
- **`attribute` always has a value.** For a reader without the attribute it is an empty list, not
  undefined, so an `else` chain does not skip the branch that uses it.
- **Names of tags, teams, groups and claims given to the library's functions are literals, and Baleia must
  know them.** A column's name may be a variable that comes from `lib.columns`. Baleia knows a tag that some
  table of the catalog has (0033), an existing team, a claim the admin listed, and a group that some user
  had at their latest sign-in, which is all Baleia stores (0028). Any other tag or group is accepted only if
  the upload declares it, and the publish shows it. This covers a tag or group that is still to come, and a
  group whose last member left. A policy that needs a pattern reads `groups`, as in `some g in lib.groups;
  startswith(g, "sales-")`.

These rules are for the policy. Its tests are ordinary Rego, may use `input` (they need `with input as`),
and are not published in the bundle.

The input behind the library is Baleia's own, so a policy never depends on Trino's format:

```json
{
  "subject": {
    "user": "3f0c…",
    "teams": ["finance"],
    "groups": ["sales"],
    "attributes": {"regions": ["BR"]}
  },
  "table": {
    "catalog": "lake", "schema": "sales", "name": "orders",
    "tags": ["regional"],
    "columns": {
      "region": {"type": "varchar", "tags": ["public"]},
      "email": {"type": "varchar", "tags": ["pii"]},
      "phone": {"type": "varchar", "tags": ["contact"]},
      "notes": {"type": "varchar", "tags": []}
    }
  }
}
```

### What a policy looks like

The policy of a catalog that chose the name `lake`:

```rego
package baleia.custom.lake

import rego.v1

import data.baleia.lib

decision := {"rows": rows, "masks": masks}

# Rows: the first branch that matches answers, and the last one shows nothing.
rows := "all" if {
	lib.in_group("global-sales")
} else := [{"column": "region", "op": "in", "values": lib.attribute("regions")}] if {
	lib.table_tagged("regional")
} else := "all" if {
	lib.table_tagged("shared")
} else := []

# Columns: one answer for each, and the last branch hides it.
masks[name] := mask(name) if some name in lib.columns

mask(name) := {"type": "none"} if {
	lib.in_group("privacy")
} else := {"type": "null"} if {
	lib.column_tagged(name, "pii")
} else := {"type": "partial", "keep": 4, "from": "end"} if {
	lib.column_tagged(name, "contact")
} else := {"type": "none"} if {
	lib.column_tagged(name, "public")
} else := {"type": "null"}
```

For the input above Trino gets the filter `"region" IN ('BR')`, `region` as it is, the last four
characters of `phone`, and `NULL` for `email` and for `notes`, which nobody has tagged. A reader with no
`regions` attribute sees no rows, also when the table is tagged both `regional` and `shared`.

Its tests, sent with it:

```rego
package baleia.custom.lake_test

import rego.v1

import data.baleia.custom.lake

table(tags) := {
	"catalog": "lake", "schema": "sales", "name": "orders", "tags": tags,
	"columns": {
		"region": {"type": "varchar", "tags": ["public"]},
		"email": {"type": "varchar", "tags": ["pii"]},
		"notes": {"type": "varchar", "tags": []},
	},
}

reader(attributes) := {"groups": ["sales"], "teams": [], "attributes": attributes}

test_analyst_reads_own_region if {
	d := lake.decision with input as {"subject": reader({"regions": ["BR"]}), "table": table(["regional", "shared"])}
	d.rows == [{"column": "region", "op": "in", "values": ["BR"]}]
	d.masks == {"region": {"type": "none"}, "email": {"type": "null"}, "notes": {"type": "null"}}
}

test_reader_without_regions_sees_no_rows if {
	d := lake.decision with input as {"subject": reader({}), "table": table(["regional", "shared"])}
	d.rows == [{"column": "region", "op": "in", "values": []}]
}

test_untagged_table_shows_no_rows if {
	d := lake.decision with input as {"subject": reader({"regions": ["BR"]}), "table": table([])}
	d.rows == []
}
```

### The decision is complete, and the core checks it

| The policy returns | The core does |
|---|---|
| `"rows": "all"` | Adds no filter |
| `"rows": []` | Filter `false` |
| `"rows"` with conditions | Writes the SQL and quotes names and values |
| A condition with no values | That condition is `false`, whatever its operator |
| A mask of type `none` | Leaves the column to the form |
| No entry for a column | `NULL` |
| No decision, or a malformed one | Filter `false`, and `NULL` in every column |
| Two different values for one key | OPA returns an error and the statement fails |

And whatever the policy says:

- **Filters are AND-ed** with the ones from the form.
- **Different masks from the form and the policy** on one column make it `NULL`.
- **A table the bundle does not know gets the filter `false`**, and the policy is not asked. A new table
  is empty to users until the metadata sync brings it.
- **The catalog's own metadata is not a table of the policy.** `information_schema`, and the metadata tables
  0028 leaves readable (`$history`, `$refs`, `$snapshots`, `$properties`, `$metadata_log_entries`), get no
  filter and no mask, so users can browse the catalog.
- **A column the bundle does not know is `NULL`.** It counts as a mask, so Trino refuses `INSERT`, `UPDATE`,
  `DELETE` and `MERGE` on that table until the next metadata sync, even for a reader who sees it whole.
- **Hidden columns** (`$partition`, `$path`, `$file_modified_time` and the like) are `NULL` when the table
  has a filter or another mask for that reader, because partition values and paths carry data. On a table
  the reader sees whole they are left alone, so that writes keep working.
- **Side doors close for the whole catalog.** Every table counts as policied for the rules of 0028 on
  `$files`, `table_changes` and DEFINER views.
- **Trusted identities are never filtered**, as in 0028.
- **A tag change that is not approved yet** (0033) makes the core ask the policy twice, with the approved tags
  and with the current ones, and apply the stricter result. Tried on OPA 1.22.4: a new `pii` hid its column,
  and a new `shared` or `public` showed nothing.

A policy decides rows and masks only, never who may open a table. On a Polaris with the OPA authorizer, every
table of a catalog with a policy opens only for a Baleia session
([0035](0035-polaris-enforces-object-access.md)).

So a policy can only narrow what users see. It can still be valid and wrong:

- **The wrong name on the right rule**, when both names exist. Tests and the preview are for that.
- **A test for absence written another way**, such as `count(lib.attribute("regions")) == 0`, or an `every`
  over an empty list. It is legitimate Rego and Baleia does not refuse it. The check of a reader with
  nothing, below, finds the ones that open a table by themselves, but not one next to a condition that
  reader fails, such as `lib.in_group("sales")`.
- **An exception that depends on something missing.** A branch that hides tables tagged `restricted`, before
  one that shows a group every table, protects a table only once it is tagged. The documentation tells
  authors to tag what is open, not what is closed.

### Rules return conditions, not SQL

A policy does not write SQL text. The core writes it, and puts a value that comes from a token in it only as a
quoted literal, so the value can never act as SQL.

- **Rows** are a list of conditions on the table's columns, all required. An item of the list may be one
  `any` group of conditions. They nest no deeper, because Rego has no recursion.
- **The core casts each value to the column's type**, with `TRY_CAST`. A value that does not fit matches no
  row, instead of failing the statement.
- **Masks** are `none`, or a template the form already has: `null`, `constant`, `partial`, `sha256`. A
  template that does not fit the column's type gives `NULL`.
- **Anything else is a named expression.** It is saved in Baleia, checked by the restricted language and
  the type check of 0028, and the policy refers to it by name.

### Attributes

- They come from claims of the identity provider's token. An admin lists the claims to read; no other
  claim is stored or put in the bundle.
- They are as fresh as groups are in 0028: read at sign-in or token refresh.
- Local users and service accounts have none, so a rule that needs one gives them no rows.

### How a policy is published

**Git is the source, and the customer's CI sends it.** The pipeline uploads the policy, its tests and a
list of **sample subjects** to Baleia's API. Baleia holds no Git credentials.

A sample subject is a name with teams, groups and attributes, such as "analyst in Brazil". It is not a
real person. Baleia always adds one with nothing at all.

Baleia refuses an upload, with the reasons, unless it:

- passes `opa check --strict` **together with the core, the library and the policies of the other catalogs**,
  since one bundle carries them all;
- follows the rules for the policy above;
- ships tests, and passes them. Tests may not use built-in functions that reach the network or the
  environment;
- shows nothing to the subject with nothing at all, on a copy of every table of the catalog **without
  its tags**: no rows, and every column `NULL`;
- returns a complete decision, without errors and within a time limit, for **every sample subject on
  every table** of the catalog. "No rows" is a complete decision; a missing one is not.

Then:

- **An upload is a draft.** Publishing shows what changes for each sample subject.
- **Publishing repeats the last check**, since tables and tags may have changed.
- **A tag that would show more data waits for approval** (0033), so it cannot open a table on its own.
- **A new or renamed table is checked before it enters the bundle**, for the subject with nothing at all.
  When a metadata sync brings a table that fails, because a rule opens it by name, Baleia leaves it out of
  the revision and the policy screen says why. The core then shows no rows of it.
- **Nothing else that changes later is checked before it takes effect.** The core's table above decides what
  happens then.
- **Whoever manages the catalog's policies** (0028) may upload and publish, and so may the service accounts
  they allow. It reaches no other catalog.

The checks and the preview run in the worker, with limits on time and memory, because they execute Rego that
Baleia did not write. The API never runs it.

### The preview runs the real Rego

The preview evaluates the core and the policy with OPA's own engine, at the sidecar's version. It
replaces the Go copy of 0031. It still reads no data and runs nothing as the subject. Two rules of 0031
change for a catalog with a policy:

- `referenced_groups` also lists the groups the policy names. When the policy reads `lib.groups`, the
  response says the list may be incomplete.
- Attributes, like groups, are never read for a person. The caller assumes them or picks a sample
  subject.

### The form stays

It is the simple mode, for a deployment that has nobody who writes Rego. A Rego editor in the web app
is not part of this decision.

### Versions of the bundle and of the library

A bundle an engine's OPA cannot read or compile is never activated. That OPA keeps the previous one until
its lease ends, and then denies every user, on every catalog of the engine. Every policy must therefore
compile on every engine with `data_policies: true`, since they all fetch the same bundle.

- **The library travels with the policy**, so its version is always the one the upload was checked against.
  It does not depend on the plugin release an engine runs, nor on which bundle OPA activates first.
- **The bundle's format.** Tags, columns, attributes and the call to the policies need `format_version` 2. The
  core that reads version 2 also reads version 1. Baleia writes version 2, and accepts a policy, only when
  every one of those engines runs a plugin release whose core reads it. Baleia knows the release from the
  policy digest the engine's OPA reports (0028).
- **An engine whose release is unknown refuses the policy:** one that has not reported, or that runs an
  operator's own Rego. The refusal names the engine.
- **An engine that joins later** is held to the same check before it may have `data_policies: true`.
- **OPA's own version.** The built-in functions a policy may use are those of the oldest OPA that Baleia
  supports.
- **Library functions are added, never changed or removed**, within a `format_version`.
- **Going back to a plugin release that reads only version 1** needs every catalog's Rego turned off first. Baleia
  cannot stop an operator from doing it; the engine then shows as unhealthy, and the upgrade guide says so.

### A slow policy

Three limits together, because the spike showed that the timeout alone does not protect the other catalogs:

- **At upload, a time limit for each decision**, well below Trino's timeout.
- **The chart sets `opa.http-client.request-timeout` to 2 s**, for each request to OPA. When one takes
  longer, the statement fails and OPA stops evaluating.
- **The chart raises `opa.http-client.max-connections-per-server`** above its default of 20, so that slow
  decisions do not hold every connection to OPA.

## Order of work

1. **Spike** on a real Trino (#1573). Done, see "Spike results".
2. The core that reads both formats, in a plugin release, and the library, in Baleia (#1574, #1575). #1574
   also tests what the spike did not: the cast of values, and the slow policy with the three limits in place.
3. Attributes, upload, checks and publish.
4. The preview on OPA's engine.

## Consequences

- An organization can keep its data policies in Git without running OPA.
- A mistake in a policy can stop every query on its catalog. That is the intended direction of failure, and
  it makes a fast rollback part of the feature. Other catalogs keep working: a policy with two conflicting
  decisions failed only for its own catalog on OPA 1.22.4.
- All policies share one OPA, so a slow one can delay the others. The checks only find what is slow for the
  sample subjects. For everybody else the limit is the time Trino waits for OPA
  (`opa.http-client.request-timeout`), which the chart must set: the statement fails, and OPA 1.22.4 stopped
  evaluating as soon as the caller gave up. The timeout does not by itself protect the other catalogs, see
  "A slow policy" under "Spike results".
- Rules that two catalogs share are written in both, by the customer's CI if they like.
- With a policy like the example, a table or column is hidden until it is tagged or the reader is in a
  group that sees everything. That comes from how the policy is written: Baleia guarantees it only for a
  reader with no teams, groups or attributes. Turning a policy on takes tagging work first.
- **It can stop users from writing.** Trino refuses every write to a table with a column mask (0028), and a
  hidden column is a masked one. With the example, one untagged column is enough: ordinary users can no
  longer insert into, update or delete from that table. A row filter alone also takes `DELETE` away, which 0028
  allows, because the hidden columns are then masked. The publish lists the tables each sample subject
  could write to before and no longer can.
- Baleia gains a dependency on OPA's Go library, and its version must follow the sidecar's.
- `baleia.lib` is a public contract, as the bundle is.
- The bundle carries code as well as data, so its signature now protects rules too. The core stays in the
  plugin release, where a bundle cannot replace it.
- One engine on a plugin release that reads only version 1 keeps the whole deployment from using Rego of its own.
- The bundle contract changes. Operators with their own Rego (0028) must follow it.

## Spike results (#1573)

Trino 484, `baleia-catalog-guard` 0.11.0 and OPA 1.22.4 (pinned by digest) on a single-node minikube
(16 CPUs, 46 GiB, shared with the development stack). One coordinator with a 3 GiB limit; OPA with no CPU or
memory limit, the chart's default (`resources: {}`); OPA's bundle directory on a 64 MiB persistent volume.
Iceberg tables. The library, the core extension and the measuring scripts were a throwaway prototype and are
not kept. The policy measured is the example above.

| # | Question | Result | Consequence |
|---|---|---|---|
| 1 | Writes | A table seen whole accepts them all. With only `$path` masked, `UPDATE`, `DELETE`, `MERGE` and `optimize` are refused; `INSERT` and `CREATE OR REPLACE` are not. | The hidden-column rule stands. `CREATE OR REPLACE` destroys data, see below. |
| 2 | Restarts | Pass. With the bundle server down, 6 pod restarts and 6 OPA container kills came back with the persisted Rego and data, and denied every user when the lease ended. | The persistent volume is required. |
| 3 | Size and latency | 10,000 tables of 20 columns: 10.2 MB of data, 637 kB compressed, 577 MiB in OPA. A decision takes 3-4 ms at p99. A join of 5 tables spends 119 ms in analysis, 69 ms with form policies. | Acceptable. OPA needs memory for it. |
| 4 | A slow policy | Up to 4 concurrent slow statements cost the other catalog little. With 24, its statements waited up to 93 s, and 2.3 s with a 2 s timeout. | A timeout is not enough. |
| 5 | Cost of the checks | 10,000 tables x 20 subjects: 58 s on one core, 11 s on 16; under 220 MiB. | Feasible in the worker. |

**Where the design did not work as first written.** The decision above has the changes.

- **The catalog's own metadata disappears.** `information_schema` and tables such as `t$history` are tables
  the bundle does not know, so they get the filter `false`: `SHOW SCHEMAS`, `SHOW TABLES` and `DESCRIBE`
  returned nothing to users, and `$history`, `$snapshots` and `$refs` were empty. With those left
  out of the policy, `DESCRIBE`, `information_schema.columns`, `$history` and
  `$snapshots` answered again, and `$files` stayed denied.
- **Conditions cannot be nested freely.** Rego has no recursion: a translation of nested `all` and `any` does
  not compile (`rego_recursion_error`). The prototype took a list of conditions, all
  required, where an item may be one `any` group.
- **A string value on a column of another type fails the statement.** `"values": ["BR"]` on a `bigint` column
  gave `TYPE_MISMATCH`. Attributes come from token claims, so the upload cannot find it. The cast was not
  tried.
- **Slow decisions block the other catalogs** beyond Trino's connections to OPA, see "A slow policy".

**Writes.** A normal user, one fresh table per cell:

| Policy on the table | INSERT | UPDATE | DELETE | MERGE | `optimize` | `CREATE OR REPLACE ... AS SELECT` from itself |
|---|---|---|---|---|---|---|
| Seen whole | yes | yes | yes | yes | yes | yes |
| Only `$path` masked | yes | no | no | no | no | yes |
| Row filter, hidden columns masked | matching rows | no | no | no | no | yes, **hidden rows lost** |
| Row filter, hidden columns not masked | matching rows | no | visible rows | no | no | yes, **hidden rows lost** |
| One column masked | no | no | no | no | no | yes, **column saved as `NULL`** |

- The errors are `NOT_SUPPORTED`: "Updating a table with column masks is not supported" (or "with a row
  filter"), "Delete from table with column mask", "Cannot merge into a table with column masks" (or "row
  filters") and "ALTER TABLE EXECUTE is not supported for table with column masks" (or "row filter"). A row
  that does not match the filter is `PERMISSION_DENIED`, "Cannot insert row that does not match a row filter".
- `CREATE TABLE AS` to a new table copied only what the reader saw. `CREATE OR REPLACE` with other data was
  accepted in every row of the table. This is Trino's doing, so form policies (0028) have it too: #1614.
- A filtered reader gets `NULL` in `$partition`, `$path` and `$file_modified_time`; the same mask works for
  the `varchar` and the `timestamp` types.
- A column the bundle does not know is a mask, so a table seen whole refuses `INSERT`, `UPDATE` and `DELETE`
  from the moment someone adds a column until the next metadata sync.

**Restarts.** OPA answered 2.3-2.5 s after its process was killed, and a new pod was ready in 13-16 s, mostly
Trino. Decisions were right for both bundles until the lease: the last one came 0.2-1.0 s before `not_after`
and the first denial between 0.5 s before and 0.3 s after it, in whole seconds. Trusted identities passed, and
a pod restarted after the lease still denied. With `emptyDir` instead of the volume, a container restart
recovered and a pod restart did not: not ready after 90 s, every user denied.

**Size.** The same tables, with a different set of columns in each:

| Tables x columns | Data / compressed, policy | Data / compressed, form | OPA resident, policy / form | Activation, policy / form |
|---|---|---|---|---|
| 100 x 20 | 140 kB / 16 kB | 74 kB / 9 kB | 53 / 52 MiB | 50 / 15 ms |
| 1,000 x 20 | 1.1 MB / 74 kB | 453 kB / 21 kB | 119 / 73 MiB | 346 / 49 ms |
| 10,000 x 20 | 10.2 MB / 637 kB | 4.3 MB / 125 kB | 577 / 217 MiB | 3.7 / 0.4 s |
| 1,000 x 100 | 5.0 MB / 312 kB | 1.3 MB / 50 kB | 341 / 115 MiB | 1.8 / 0.1 s |

Activating a new revision did not hold up decisions (one request of 127 ms in 6,000 at 10,000 tables). OPA
served the persisted 10,000 tables again 2.1 s after being killed.

**Latency of a decision**, p50 / p95 / p99 in ms, 1,000 requests timed by OPA. The number of tables did not
matter, the number of columns did:

| Request | Policy, 20 columns | Form, 20 columns | Policy, 100 columns | Form, 100 columns |
|---|---|---|---|---|
| `allow` | 0.10 / 0.13 / 0.17 | 0.11 / 0.15 / 0.20 | 0.15 / 0.21 / 0.25 | 0.13 / 0.18 / 0.36 |
| `row_filters` | 0.61 / 1.07 / 1.20 | 0.18 / 0.24 / 0.33 | 2.09 / 2.56 / 2.93 | 0.18 / 0.23 / 0.36 |
| `batch_column_masks` | 2.87 / 3.57 / 4.12 | 0.74 / 1.21 / 1.37 | 10.3 / 12.0 / 14.3 | 2.97 / 3.94 / 4.68 |

Timed from the Trino container with `curl`, the p50 is 0.1-0.7 ms higher. Trino's own client was not timed.
The core must ask the policy inside a function, so that OPA evaluates it once per table and request and not
once per column.

**Statements** at 10,000 tables, p50 (p95) in ms, 100 runs after 150 to warm up, load average 3.5-4.7:

| | No OPA | Form | Policy |
|---|---|---|---|
| 1 table, analysis | 10 (11) | 14 (20) | 24 (38) |
| 1 table, elapsed | 33 (39) | 34 (49) | 44 (59) |
| 5-table join, analysis | 35 (40) | 69 (90) | 119 (144) |
| 5-table join, elapsed | 90 (99) | 133 (163) | 164 (208) |

Planning time moved much less (join: 16, 24 and 27 ms). The join returned no row under the policy and one
otherwise, since the example hides the untagged `id`.

**A slow policy.** A second catalog whose policy does about 0.1, 1 or 10 s of CPU work per decision, with no
timeout set. p50 of a statement on the fast catalog, in ms, by concurrent statements on the slow one:

| Slow decision | 0 | 1 | 4 | 16 | 24 |
|---|---|---|---|---|---|
| 0.1 s | 67 | 70 | 84 | 273 | 854 |
| 1 s | 66 | 69 | 80 | 403 | 9,400 |
| 10 s | 66 | 68 | 79 | 409 | 93,000 (one statement) |

- At 16 and 24 the policy kept 11-14 of the 16 CPUs busy, and the fast catalog's own decisions went from 3 ms
  to 8-13 ms at p50 (20-63 ms at p99).
- At 24 the statements waited far longer than their decisions took. Trino 484 allows 20 connections to a
  server (`opa.http-client.max-connections-per-server`, the default it logs at start, with HTTP/2 off). That
  the limit is the cause is **inferred** from the jump between 16 and 24; 24 statements with a higher limit
  were not run.
- `opa.http-client.request-timeout` exists, and its default is 5 minutes. With the default, a statement on
  the 10 s policy succeeded after 19-21 s, with one `row_filters` and one `batch_column_masks` evaluation.
- With 2 s, it failed after 2.1-3.1 s with `GENERIC_INTERNAL_ERROR: Failed to query OPA backend`. Trino did
  not retry, and OPA stopped evaluating ("context canceled", no CPU used afterwards). With 24 such statements
  in a loop, the fast catalog still took 2.3 s at p50 (p95 4 s, 78 ms alone) and none of its statements failed.
- **Suggested value: 2 s.** It is more than 100 times the p99 of a decision (4 ms, 14 ms at 100 columns).
  It bounds each request to OPA, not the whole statement, which makes several, nor the queue for a
  connection. Keeping other catalogs unaffected also takes a time limit at upload well below it and a higher
  `max-connections-per-server`.

**Cost of the checks**, OPA's Go library 1.22.4, one `PrepareForEval` and one evaluation of the policy per
subject and table:

| | 1 core | 4 cores | 16 cores |
|---|---|---|---|
| 1,000 tables x 20 subjects | 6.1 s, 33 MiB | 1.7 s, 36 MiB | 1.4 s, 65 MiB |
| 10,000 tables x 20 subjects | 58 s, 121 MiB | 17.5 s, 146 MiB | 11 s, 211 MiB |

The subject with nothing over 10,000 untagged tables took 3.2 s on one core. Preparing the query took 1.3 ms,
and `opa check --strict` of the core, the library and one policy 19 ms.

**Other statements of this record, confirmed.** A policy with two conflicting decisions compiles and fails
only the statements that touch its catalog (OPA answers 500); a catalog with another policy and one without
any were unaffected. A policy whose decision has the wrong shape (`true`, `"all"`, `rows: 1`) still compiles
with the core.

**Not measured:** timeouts of 1 and 5 s; a CPU limit on OPA; 24 slow statements with more connections; a
cluster with workers or more than one node; several catalogs with policies in one check; the upload's other
checks, the approved-and-current tags rule and the preview.

## Current compliance

Nothing of this is implemented.

## Alternatives considered

- **Replacing the core with the customer's Rego.** Rejected: denying without a valid bundle and closing
  the side doors would become every customer's job. Whoever wants full control uses an external OPA
  (0033).
- **One policy for the whole deployment.** Rejected: a rule written for a table of one catalog would reach a
  table with the same name in another, and every team would share one file and one release.
- **Policies that read `input` directly.** Rejected: a misspelled field is silent and can open the data.
- **`not` on the library, with a warning.** Rejected: the three rules under "Context" look right in a
  review, and pass `opa check --strict`.
- **The library in the plugin release**, next to the core. Rejected: the policy would then depend on another
  bundle, and an OPA that restarts while Baleia is down would not load it. It would also tie the functions a
  policy may use to the oldest release in use.
- **Masking hidden columns on every governed table.** Rejected: it would refuse most writes on tables with
  nothing to hide.
- **A small subset of Rego**, without comparisons, comprehensions or built-in functions. Rejected: it
  closes a few more mistakes and takes away the reason to write Rego.
- **A missing mask means "no mask".** Rejected: a rule that never matches would show the column.
- **Policies that return SQL text.** Rejected: it opens SQL injection through attributes, and Baleia could
  no longer check an expression before Trino runs it.
- **Checking an upload against every real user.** Rejected: the cost grows with users times tables, and
  the results would show a publisher other people's groups.
- **A Rego editor first.** Rejected as a first step: people who write Rego already have an editor, Git
  and review. What they lack is data for their rules.
- **OPA Studio as the policy service.** Rejected: it is a console for Rego and OPA with no notion of
  tables or users, no user accounts and no audit log.
