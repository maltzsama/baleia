---
description: "Use your organization's own OPA for row filters and column masks on Trino with Baleia: a tested Rego policy to start from, its data, and the rules it must keep."
---

# Your own OPA

If your organization already runs [OPA](https://www.openpolicyagent.org/), Trino
can ask it for row filters and column masks instead of using the policies written
in Baleia ([data policies](data-policies.md)). This page gives you a tested policy
to start from and explains the rules it keeps.

The policy is ordinary Rego for
[Trino's OPA access control](https://trino.io/docs/current/security/opa-access-control.html).
It is yours: copy it, rename the package and change the rules. The design is in
[ADR 0033](adr/0033-external-data-policies-and-tags.md).

> **Set `BALEIA_DATA_POLICIES=external`** ([data policies](data-policies.md#the-customers-own-opa)):
> Baleia's policy screens become read-only, and every catalog is withheld from
> engines that do not ask your OPA: [SQE](sqe.md) always, and Trino engines
> whose **Data policies** flag is off. A Trino engine asks it when that flag is
> on. The checks on a running OPA and the release of a catalog for engines that
> do not ask it are recorded in [ADR 0033](adr/0033-external-data-policies-and-tags.md)
> and not implemented yet.

## What you get

| File | What it is |
|---|---|
| [`deploy/opa/external/trino.rego`](https://github.com/maltzsama/baleia/blob/main/deploy/opa/external/trino.rego) | The policy, package `acme.trino` |
| [`deploy/opa/external/trino_test.rego`](https://github.com/maltzsama/baleia/blob/main/deploy/opa/external/trino_test.rego) | Its tests |
| [`deploy/opa/baleia/testdata/trino484`](https://github.com/maltzsama/baleia/tree/main/deploy/opa/baleia/testdata/trino484) | The requests recorded from Trino 484 that the tests replay |

It has two example rules, to replace with yours: only the group `global-sales`
sees the orders of every region, and only the group `privacy` sees columns tagged
`pii`.

It decides rows and columns, not who may open a table. Every user it knows passes
`allow`, so keep Trino's base rules and Baleia's catalog guard next to it
([architecture](architecture.md#trino-security-model)).

## The data it reads

You build this data and load it into your OPA, for example as a bundle:

```json
{
  "acme": {
    "trusted": ["baleia_admin", "baleia"],
    "groups": {
      "u_0b0e4c1e-6a53-4f0e-9a52-1f3c6f1f7a10": ["privacy"],
      "u_5d1f7a86-2f0c-4a3e-8a57-9b1f0f6f2c33": []
    },
    "tags": {
      "lake": {
        "sales": {
          "orders": {
            "id": [],
            "region": [],
            "email": ["pii", "contact"]
          }
        }
      }
    }
  }
}
```

- **`trusted`**: the values of `BALEIA_TRINO_ADMIN_USER` and
  `BALEIA_TRINO_SERVICE_USER`.
- **`groups`**: every user that may run queries, by the name Trino sends, with
  their groups. A user without groups has an empty list.
- **`tags`**: every column of every table and view, by catalog, schema and table,
  with its tags. A column without tags has an empty list. Trino sends names in
  lowercase.

## Connecting Trino

Create the access control file, with the address of your OPA, and list it last in
`access-control.config-files`:

```properties
access-control.name=opa
opa.policy.uri=http://localhost:8181/v1/data/acme/trino/allow
opa.policy.batched-uri=http://localhost:8181/v1/data/acme/trino/batch
opa.policy.row-filters-uri=http://localhost:8181/v1/data/acme/trino/row_filters
opa.policy.column-masking-uri=http://localhost:8181/v1/data/acme/trino/column_mask
opa.policy.batch-column-masking-uri=http://localhost:8181/v1/data/acme/trino/batch_column_masks
```

Set all five, and define all five rules. What Trino does without one of them:

- `row_filters` or `column_mask` undefined, or the row filters address unset: no
  filter or no mask, without an error.
- The batch column masking address unset: Trino asks `column-masking-uri`, one
  column at a time. With both unset: no masks, without an error.
- The batch column masking address set and `batch_column_masks` undefined: the
  query fails. The rule must always return a list, empty when there is no mask, as
  the `contains` rule in the policy does.
- `allow` or `batch` undefined: access is denied, or nothing is listed.

If OPA cannot be reached, every statement on that engine fails, Baleia's own
included.

## The rules to keep

ADR 0033 lists
[what an external policy must do](adr/0033-external-data-policies-and-tags.md#what-the-external-policy-must-do).
Keep these when you change the policy:

| Rule | Why | In the policy |
|---|---|---|
| Let Baleia's trusted identities through, unfiltered | Sync, table health and maintenance run as them. Maintenance that rewrites a filtered table would drop rows | `trusted` |
| Know the names Trino sends | They are `u_<uuid>` by default, or e-mails with [`BALEIA_TRINO_USER_IDENTITY=email`](configuration.md), for the whole deployment | the keys of `groups` |
| Deny users the data does not know, and everyone while the data is missing | Without the data the policy cannot tell what to hide | the second `allow` |
| Deny `ImpersonateUser` to everyone but the trusted identities | A user could become a trusted identity | the second `allow` |
| Mask columns the data does not list | A new column stays hidden until somebody lists it | the second `masked` |
| Close the side doors | They show a table's values under another name, where no filter or mask applies | `side_door` |
| Answer all five endpoints | A missing row filter or column mask can show the data without an error | `allow`, `batch`, `row_filters`, `column_mask`, `batch_column_masks` |

### Columns that are not masked

A column the data does not list is `NULL` for every group, except:

- **Trino's hidden columns**, whose names start with `$`, such as `$path`. A mask
  on them blocks writes. `$path` and `$partition` can show partition values, so do
  not partition a table by a value you mask.
- **`information_schema`**, which holds the names of tables and columns, not their
  rows. `SHOW TABLES` and `SHOW COLUMNS` read it, and would come back empty. Trino's
  own file-based access control does not mask it either.
- **The metadata tables without column values**: `$history`,
  `$metadata_log_entries`, `$properties`, `$refs` and `$snapshots`.
  [ADR 0028](adr/0028-data-policies-opa-trino.md#what-opa-decides) keeps them
  readable for time travel.

The tables of Trino's `system` catalog are masked like any other. List their
columns if your clients read them, as some JDBC tools do with `system.jdbc`.

### Side doors

Users are denied, on every table:

- the Iceberg metadata tables that carry column values: `$files`, `$entries`,
  `$all_files`, `$all_entries`, `$partitions`, `$manifests` and `$all_manifests`;
- the `table_changes` function, which returns changed rows.

This list is for Iceberg REST catalogs. Other catalogs have more, which you must
close yourself: for example the `query` function of the PostgreSQL and MySQL
connectors, which sends SQL to the database as it is, and
`$materialized_view_storage` where a catalog has materialized views.

OPA protects only what goes through Trino. Close the
[other paths to the data](data-policies.md#deployment-requirements) too.

### Views of a trusted identity

Trino runs a `SECURITY DEFINER` view as its owner and does not tell OPA who is
reading it. A `DEFINER` view owned by a trusted identity therefore returns the
table's rows unfiltered and unmasked to whoever may read the view, and no Rego can
detect it. With `BALEIA_DATA_POLICIES=off` or `external`, Baleia does not check
these views for your policy: its publish-time check belongs to policies written
in Baleia.

No trusted identity may own a `SECURITY DEFINER` view over a table that your policy
filters or masks. Create such views as `SECURITY INVOKER`, which applies each
reader's filters and masks ([ADR 0028](adr/0028-data-policies-opa-trino.md#views)).

## What it does to writes

Trino 484 refuses every write to a table when a mask applies to the user, and
`UPDATE` and `MERGE` when a row filter does
([ADR 0028](adr/0028-data-policies-opa-trino.md#writes-on-policied-tables-trino-484)).
A new table has no entry in the data, so its columns read as `NULL` and users
cannot write to it until you list them. Trusted identities are not affected.

## Testing your policy

From a checkout of Baleia, with OPA 1.22.4 as in Baleia's CI:

```bash
opa check --strict deploy/opa/external
opa fmt --list --fail deploy/opa/external
opa test -v deploy/opa/external testdata:deploy/opa/baleia/testdata
```

In your own repository, copy the policy and its tests to one directory and the
recorded requests to `testdata/trino484` inside it, then run `opa test -v .` there.
Leave your real data out of that directory: some tests check what happens without
it.

The tests cover each endpoint, unknown users, impersonation, missing data, columns
the data does not list, Trino's hidden columns and the side doors. Keep them when
you change the rules, and run them again before you upgrade Trino: the recorded
requests are from Trino 484.
