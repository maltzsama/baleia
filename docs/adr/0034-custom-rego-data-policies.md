# 0034. Data policies are written in Rego, in the contract of the engine that asks

- Status: Accepted
- Date: 2026-12-31
- Issues: #1561, #1573 (spike)
- Extends: [0033](0033-external-data-policies-and-tags.md). Adjusts [0028](0028-data-policies-opa-trino.md):
  the bundle may carry Rego, and "OPA is no second RBAC" lets a catalog's Rego deny.

## Context

The form of [0028](0028-data-policies-opa-trino.md) says less than people need. Rego says all of it, and is what
organizations already use to write policies as code.

The products that ask OPA already say what they send and what they expect:

- **Trino** documents the input of its OPA plugin and its answers: `allow`, the batch filter, `rowFilters`
  and `columnMask` with an `expression` in SQL
  ([Trino 484](https://trino.io/docs/484/security/opa-access-control.html)).
- **Polaris** documents the input of its OPA authorizer, which answers allow or deny
  ([Polaris 1.10](https://polaris.apache.org/releases/1.10.0/managing-security/external-pdp/opa/)).

People who write Rego for data know these contracts, and their examples, tests and tools are built on them. A
policy format is not Baleia's to invent.

## Decision

### Ordinary Rego, in the engine's contract

- **Rego is written for the contract of the product that asks:** Trino's for Trino, Polaris's for Polaris. The
  same holds for any engine Baleia supports later.
- **Baleia adds no library, no format for conditions or masks, and no rules of its own about the language.**
- **It is written in one of two places**, by who runs the OPA (0033):
  - `opa`: in Baleia, one policy per catalog, as below.
  - `external`: in the customer's own OPA. How it is kept and distributed is theirs to decide.

### Each catalog's Rego, in Baleia

Whoever manages a catalog's policies writes, tests, publishes and rolls back its Rego in the web app or through
the API. It runs in Baleia's OPA.

```rego
package catalogs.lake

import rego.v1

rowFilters contains {"expression": "region = 'BR'"} if {
	input.action.resource.table.schemaName == "sales"
	input.action.resource.table.tableName == "orders"
}

columnMask := {"expression": "NULL"} if {
	column := input.action.resource.column
	"pii" in data.tags[column.catalogName][column.schemaName][column.tableName][column.columnName]
}
```

- **The rules are the ones of Trino's documentation:** `rowFilters`, `columnMask` and `allow`, over the `input`
  Trino sends.
- **The package is `catalogs.<catalog>`.** Trino has one OPA address for all catalogs, so the package says which
  one a policy is for. This name is Baleia's; the rest of the file is Trino's contract. A file with another
  package is refused.
- **A catalog's Rego answers only for that catalog**, also for tables of the same name in another one.
- **`allow` is optional and can only deny.** Baleia's own `allow` (the lease, unknown identities, the side doors of
  0028) applies as well.
- **Baleia answers Trino's batch requests from `columnMask`.** A file that defines `batch` or `batchColumnMasks` is
  refused, because nothing would read it.
- **The data it can read:** the tags of each column in `data.tags`, taken from the table's metadata (0033), and the
  users, teams and groups in the bundle's `subjects` (0028).
- **Baleia's trusted identities never reach it**, so sync and maintenance see every row.
- **A catalog uses the form or Rego, not both.** The form keeps working for the catalogs that use it. Publishing
  Rego in a catalog with form policies replaces them, after a confirmation that says so.

### Checked before it is published

- **OPA's own tools check it:** `opa check --strict` and `opa test` with the tests written next to the policy. They
  run in the worker, never in the API process, with limits on time and memory.
- **Baleia's checks of 0033 run against it too**, with a test user and a protected table: the test user gets a
  filter or a mask, and an answer of the wrong shape closes.
- **It cannot reach the network or the server's environment.** Functions such as `http.send` and `opa.runtime` are
  left out with OPA's capabilities file.
- **The preview** asks the real OPA with Baleia's data (the subject map and the tags) for the filters and masks a
  chosen user gets on a table; it is not a copy of the rules in Go.

### Distributed as the policies are today

- **The Rego goes in the signed bundle**, with the revisions, the rollback and the lease of 0028.
- **A bundle with Rego has `format_version` 2.** An engine with an older plugin release denies, and never ignores
  the Rego. Publishing is refused while an engine that needs the bundle cannot read it.
- **An answer of the wrong shape closes.** Filters that are not a set of expressions hide every row, and two masks
  for one column fail the query.

An engine that does not ask OPA gets no contract from Baleia. Its catalogs are withheld from it, as in 0033.

## Consequences

- Rego written for Trino elsewhere runs in Baleia after its package is changed.
- The Rego carries the guarantee. A rule that does not match shows the data, and the tests and the preview are how
  its author finds out.
- One OPA answers for every catalog, so a slow rule delays them all. On Trino 484, 24 concurrent statements on
  a rule of 10 s held a statement of another catalog for 93 s (#1573).
- Baleia's signing key now covers code, not only data.

## Current compliance

Not implemented. The form is the only way to write a policy today (#1577, #1580), and the external OPA is #1565 to
#1568 and #1583.

The dispatch was tried on OPA 1.22.4, with rules from Trino's documentation in a bundle: two catalogs with a table
of the same name got their own filters, a mask by tag worked, a filter of the wrong shape hid every row, and a
conflict between masks failed only its own catalog.

## Alternatives considered

- **A Rego library and a policy format of Baleia's own.** Rejected: a policy for it would run nowhere else, and
  one an organization already has would not run in it.
- **Rego only in the customer's OPA.** Rejected: whoever wants more than the form would have to run an OPA, when
  Baleia already runs one.
- **One contract of Baleia's for every engine, translated to each.** Rejected: it is one more format to learn,
  and it can only offer what every engine has.
