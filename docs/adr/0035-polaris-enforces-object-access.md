# 0035. Polaris enforces object access through OPA, Trino enforces rows and columns

- Status: Proposed. Not to be accepted before the spike under "Open questions".
- Date: 2026-12-30
- Issues: #1561, #993
- Supersedes, once accepted and only for Polaris connections that declare the OPA authorizer:
  [0028](0028-data-policies-opa-trino.md) "Scope of the guarantee" (the two ways of closing the user's own
  token) and "Who can read: two modes". Adjusts [0027](0027-catalog-manager-rbac-administration.md): its
  administration covers only connections with the internal authorizer.
- Extends: [0033](0033-external-data-policies-and-tags.md)

## Context

[0028](0028-data-policies-opa-trino.md) enforces data policies on Trino only. A user's own token reaches
Polaris ([0015](0015-per-user-catalog-identity.md)), so the same user can read a policied table from Spark
or PyIceberg unless the network stops them. It offers Polaris's OPA authorizer as an option beside
Polaris's internal RBAC, at a time when that authorizer was beta.

Polaris 1.10.0 supports the authorizer. In its source at that tag:

- `polaris.authorization.authorizer.type=opa` turns it on, and
  `polaris.authorization.authorizer.<realm>.type` sets one realm. The older `polaris.authorization.type` is
  deprecated and still read.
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

What [0028](0028-data-policies-opa-trino.md) decides about row filters and column masks on Trino stays.

## Decision

Nothing here is implemented.

### One policy source, two enforcement points

With Baleia's policies (`BALEIA_DATA_POLICIES=opa`), Baleia publishes one signed bundle. The rules of this record
are Baleia's own policy, read from it; for an external OPA see below.

| Enforcement point | Enforces | For |
|---|---|---|
| Polaris's OPA authorizer | Access to whole objects | Every engine and client of that Polaris |
| Trino's OPA plugin | Row filters and column masks ([0028](0028-data-policies-opa-trino.md)) | Trino |

- **On a Polaris connection that declares it, Polaris is the main enforcement point for whole objects.**
  It is not an optional addition to the internal RBAC.
- **`baleia.polaris` is a second adapter** over the core and the bundle of 0028.
- **In Baleia's policy, a table with published policies opens only for a Baleia session**, recognized by the
  session role. The same user with another client's token is refused. This covers loading the table, getting
  storage credentials for it, and every other action that names it.
- **Policies are matched by warehouse.** Polaris knows its own catalog name, which is the warehouse, not the
  name of the catalog in Trino. A warehouse has one set of policies ([0033](0033-external-data-policies-and-tags.md),
  #1562). In a pair that existed before that rule, the policies cover the warehouse on Polaris.
- **In a catalog with custom Rego** ([0034](0034-custom-rego-data-policies.md)) every table counts as
  policied, one the bundle does not know included.

### The connection declares its authorizer

The `authorizer` setting of [0027](0027-catalog-manager-rbac-administration.md) stays:

- `internal`, the default: Polaris's RBAC decides, 0027 and #993 apply, and the closed-network requirement
  of 0028 holds as today. Existing connections keep working.
- `opa`: this record. It needs Polaris 1.10 or later. Baleia does not administer the internal RBAC.

Polaris older than 1.10 is supported with `internal` only.

### Who may read or write an object

Without the internal RBAC, the bundle has to say it. Otherwise OPA could only tell policied tables from
the rest.

- **Grants are to principal roles**, published with the bundle.
- **Denied by default.**
- **Never decided by principal name.** The one exception is Polaris's bootstrap `root`, which must also hold
  `service_admin` (0027).
- **The session rule comes on top:** a grant does not open a policied table outside a Baleia session.

Grants are new content of the bundle, a public contract (0028), so they need a new `format_version`.

### It fails closed

If Polaris cannot reach OPA, or OPA has no active bundle or an expired one, Polaris refuses. The exceptions
Baleia needs for itself are an open question below.

### With an external OPA

With `BALEIA_DATA_POLICIES=external` ([0033](0033-external-data-policies-and-tags.md)), not to be confused with
Polaris's `credential-mode=external`, the customer's OPA may serve Polaris too, with the customer's rules. The
session rule, the grants and the deny by default of this record are Baleia's own policy: they do not hold there
unless the customer's rules say so, and Baleia guarantees none of them. It documents this and checks nothing
more.

## Limits

- **Storage stays closed to users.** A user who can read the files reads every row.
- **Only Trino filters rows and masks columns.** A client the session rule refuses gets nothing, not a
  filtered table.
- **SQE keeps withholding catalogs with policies** ([0032](0032-sqe-experimental-engine.md)).
- **Unity, Nessie, Lakekeeper and generic REST catalogs** do not get this and keep the closed-network
  requirement.
- **Polaris cannot tell apart the users who reach it as the connection's account** (local and LDAP users,
  `user_identity` off). Grants cannot differ between them.

## Open questions

All for a spike on Polaris 1.10, before any implementation:

- **The whole realm.** The authorizer also decides for catalogs Baleia does not manage, and for the
  management API. With "denied by default", turning it on cuts off whatever the grants do not list. How are
  those covered?
- **Grants.** Their shape in the bundle (levels, actions, inheritance), who may write them, and how a
  deployment moves from its Polaris grants without losing access.
- **Lists.** `LIST_TABLES` asks once, about the namespace, so names of policied tables are listed. With
  `ENABLE_ENTITY_LEVEL_LIST_FILTERING`, off by default, Polaris asks per entry instead.
- **Credential vending.** `LOAD_TABLE` and the `_WITH_*_DELEGATION` actions. A load with delegation asks for
  write access first and then for read. The credentials endpoint asks the same questions.
- **Another name for the same data.** Do rename, register table or a view let a user reach a policied
  table's data under a name without the rule?
- **Baleia's own accounts.** Which principal roles let the connection's account and the trusted work (sync,
  health, maintenance) through, also when the bundle's lease has ended?
- **Credential mode.** The session rule is proven only with `credential-mode=external`. With `internal`,
  Polaris activates the granted roles a credential asks for, and `PRINCIPAL_ROLE:ALL` asks for all of them
  (`DefaultAuthenticator`). Is there a safe setup, or must `opa` require `external`?
- **Which Polaris asks.** Two servers or realms can each have a catalog of the same name. `context.realm`
  does not tell servers apart; a context property set by the operator may.
- **Deployment.** Who runs the OPA beside Polaris, how it reports its status to Baleia, and which plugin
  release carries `baleia.polaris`.

## Consequences

- With Baleia's policy, a policied table is closed to other clients without depending on a closed network to
  the catalog manager. So far this is proven only with Polaris's `credential-mode=external` (see "Open
  questions"). Storage still has to be closed.
- One OPA failure stops every request to that Polaris, from every engine and client, not only Trino.
- An organization that uses `opa` with Baleia's policy manages object access in Baleia's bundle, not with
  Polaris's tools.
- The bundle contract changes, so every engine's core must read the new format before Baleia writes it.
- With Baleia's policy, the identity provider is part of the guarantee: it must issue the session role only to
  Baleia's client, and never `service_admin`.

## Current compliance

Nothing of this is implemented. Today the Polaris provider has no `authorizer` setting, the bundle has no
grants and no Polaris adapter, and the only Polaris policy is the one of the spike
(`deploy/dev/opa-spike-polaris`).

## Alternatives considered

- **Leaving 0028's two modes as they are**, with the closed network as the main answer for Polaris and the OPA
  authorizer a mere option. Rejected: a policied table would stay open to other clients wherever the network is
  not closed, and a lakehouse with several engines cannot promise that it is.
- **Dropping the internal authorizer.** Rejected: existing connections and Polaris older than 1.10 would
  stop working.
- **Allowing everything but policied tables**, as the spike's policy does. Rejected: the authorizer replaces
  the RBAC, so every principal could read and write everything else.
- **Filtering rows in Polaris.** Not possible: it reads only a boolean.
- **A policy of its own for Polaris.** Rejected: two sources would drift.
