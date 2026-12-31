# 0035. Polaris enforces object access through OPA, Trino enforces rows and columns

- Status: Proposed. Not to be accepted before the spike under "Open questions".
- Date: 2026-12-30; rewritten 2026-12-31
- Issues: #1561, #993
- Supersedes, once accepted and only for Polaris connections that declare the OPA authorizer:
  [0028](0028-data-policies-opa-trino.md) "Scope of the guarantee" (the two ways of closing the user's own
  token) and "Who can read: two modes". Adjusts [0027](0027-catalog-manager-rbac-administration.md): its
  administration covers only connections with the internal authorizer.
- Extends: [0033](0033-external-data-policies-and-tags.md), [0034](0034-custom-rego-data-policies.md)

## Context

[0028](0028-data-policies-opa-trino.md) enforces data policies on Trino only. A user's own token reaches
Polaris ([0015](0015-per-user-catalog-identity.md)), so the same user can read a policied table from Spark
or PyIceberg unless the network stops them.

Polaris 1.10 supports an OPA authorizer, with a
[documented contract](https://polaris.apache.org/releases/1.10.0/managing-security/external-pdp/opa/). In its
source at that tag:

- `polaris.authorization.authorizer.type=opa` turns it on, and
  `polaris.authorization.authorizer.<realm>.type` sets one realm.
- OPA gets `actor` (principal, roles, attributes), `action`, `resource` (targets and secondaries, each with
  a type, a name and its parents, the Polaris catalog first) and `context` (request id, realm and
  properties set by the operator).
- Polaris reads only `result.allow`, a boolean. Anything else, a missing answer included, denies. It allows
  or refuses whole objects and cannot return row filters or masks (apache/polaris#137 is open).
- It replaces the internal RBAC: principal roles reach OPA as names, and grants stored in Polaris decide
  nothing.

The spike in #994 showed on Polaris 1.9 that a role the identity provider puts only on tokens issued to
Baleia's client tells a Baleia session from the same user's other tokens, with
`polaris.authentication.credential-mode=external`.

## Decision

Nothing here is implemented.

| Enforcement point | Enforces | For |
|---|---|---|
| Polaris's OPA authorizer | Access to whole objects | Every engine and client of that Polaris |
| Trino's OPA plugin | Row filters and column masks ([0028](0028-data-policies-opa-trino.md)) | Trino |

- **The rules for Polaris are the customer's Rego, in Polaris's contract**, in an OPA the customer runs
  ([0034](0034-custom-rego-data-policies.md)). They say who may read or write each object.
- **Baleia has no grants of its own for Polaris**, and no screens for them. Polaris has its RBAC, and with the
  OPA authorizer the customer has Rego.
- **Baleia publishes a tested example** of that Rego. It denies by default, and refuses a table with data
  policies outside a Baleia session, recognized by the session role: the same user with another client's token
  gets nothing.
- **The example reads the tables with policies from Baleia's signed bundle**, a public contract already
  (0028), when the policies are Baleia's. The bundle gains no grants: 0034 already adds the Rego and its
  `format_version` 2. When they are the customer's, they already know which tables those are.
- **The connection declares its authorizer**, with the `authorizer` setting of
  [0027](0027-catalog-manager-rbac-administration.md):
  - `internal`, the default: Polaris's RBAC decides, 0027 and #993 apply, and the closed-network requirement
    of 0028 holds as today. Existing connections keep working.
  - `opa`: this record. It needs Polaris 1.10 or later. Baleia does not administer the internal RBAC.

## Limits

- **Baleia does not check the rules for Polaris.** It documents them and tests the example.
- **Storage stays closed to users.** A user who can read the files reads every row.
- **Only Trino filters rows and masks columns.** A client the session rule refuses gets nothing, not a
  filtered table.
- **SQE keeps withholding catalogs with policies** ([0032](0032-sqe-experimental-engine.md)).
- **Unity, Nessie, Lakekeeper and generic REST catalogs** do not get this and keep the closed-network
  requirement.
- **Polaris cannot tell apart the users who reach it as the connection's account** (local and LDAP users,
  `user_identity` off).

## Open questions

All for a spike on Polaris 1.10, before any implementation. They settle what the example has to cover:

- **The whole realm.** The authorizer also decides for the management API and for catalogs Baleia does not
  manage. What must the example allow, so that turning it on does not lock the administrators out?
- **Lists.** `LIST_TABLES` asks once, about the namespace, so names of policied tables are listed. With
  `ENABLE_ENTITY_LEVEL_LIST_FILTERING`, off by default, Polaris asks per entry instead.
- **Credential vending.** `LOAD_TABLE` and the `_WITH_*_DELEGATION` actions. A load with delegation asks for
  write access first and then for read. The credentials endpoint asks the same questions.
- **Another name for the same data.** Do rename, register table or a view let a user reach a policied
  table's data under a name without the rule?
- **Baleia's own accounts.** What the connection's account and the trusted work (sync, health, maintenance)
  need, also when the bundle's lease has ended.
- **Credential mode.** The session rule is proven only with `credential-mode=external`. With `internal`,
  Polaris activates the granted roles a credential asks for, and `PRINCIPAL_ROLE:ALL` asks for all of them
  (`DefaultAuthenticator`). Is there a safe setup, or must `opa` require `external`?
- **Names.** Polaris sends its own catalog name, which is the warehouse, and the bundle has the name of the
  catalog in Trino. How does the example match them?

## Consequences

- A policied table can be closed to other clients without depending on a closed network to the catalog manager.
  Storage still has to be closed.
- The customer's Rego carries that guarantee, and the identity provider is part of it: it must issue the
  session role only to Baleia's client.
- Whoever uses `opa` writes and runs the rules for object access. Whoever does not want to keeps Polaris's
  RBAC and the closed network.
- One OPA failure stops every request to that Polaris, from every engine and client, not only Trino.

## Current compliance

Nothing of this is implemented. Today the Polaris provider has no `authorizer` setting, and the only Polaris
policy is the one of the spike (`deploy/dev/opa-spike-polaris`).

## Alternatives considered

- **Grants to principal roles kept in Baleia**, published in its bundle and edited in its screens. Rejected:
  Polaris already has a permission model, and this would be another one.
- **Leaving 0028's two modes as they are**, with the closed network as the main answer for Polaris. Rejected: a
  policied table would stay open to other clients wherever the network is not closed, and a lakehouse with
  several engines cannot promise that it is.
- **Dropping the internal authorizer.** Rejected: existing connections and Polaris older than 1.10 would
  stop working.
- **An example that allows everything but policied tables**, as the spike's policy does. Rejected: the
  authorizer replaces the RBAC, so every principal could read and write everything else.
- **Filtering rows in Polaris.** Not possible: it reads only a boolean.
