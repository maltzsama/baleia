# 0016. Three access layers and workspace roles

- Status: Accepted; the "workspace → catalog" layer and the grant flow are superseded by
  [0018](0018-workspace-catalog-scope.md)
- Date: 2026-11-03
- Issues: #653
- Supersedes: the workspace role matrix of #16 (D6), where a workspace member could only read and
  every write needed the workspace owner

## Context

Baleia had no role model for its own features. Global roles (`admin`, `member`), team roles (`owner`,
`member`) and space roles (`viewer`, `editor`, `manager`) existed, but nothing said who may edit
scripts or the semantic layer, run retrievers or manage a workspace. The catalog grant ended up
standing in for that, and access to data got mixed with access to Baleia.

## Decision

Three separate layers, each decided in one place:

1. **Workspace → catalog.** A catalog is linked to a workspace (`workspace_catalog_grants`), and
   only the workspace's members reach it.
2. **Catalog → data.** Inside the catalog, the catalog manager decides what each user may read or
   write, metadata included: per user, or as the connection's account
   ([ADR 0015](0015-per-user-catalog-identity.md)). Baleia never decides it.
3. **Baleia roles → Baleia features.** What a user may do in Baleia depends on their role, never on
   data permissions:

| Role | Scope | May do in Baleia |
|---|---|---|
| admin | global | The platform (connections, engines, catalogs, users, identity, workload, audit, system), and everything in every workspace |
| member | global | Enter the workspaces they belong to, with their workspace role |
| workspace admin | workspace | Members and their roles, linked catalogs, default target, spaces, settings, deletion; and everything an editor does |
| workspace editor | workspace | Create and edit saved queries and scripts, metrics, semantic models and docs, retrievers; run queries; Explore |
| workspace viewer | workspace | See content, run saved queries and Explore, run ad-hoc SQL; never create or edit content |

- **Membership.** A shared workspace's members are its team's members; a personal workspace's are
  its owner and the users it is shared with (`workspace_members`). A member's role is set per
  workspace; without one, a team owner is admin and a team member editor, as before. The owner of a
  personal workspace is always its admin.
- **Space roles only narrow.** A space role (`viewer`, `editor`, `manager`) can restrict content in a
  space, never raise it above the workspace role: viewer → viewer, editor → editor, admin → manager.
- **Agents act with their owner's role**, in the workspaces they are bound to, and never above it.
- The rule lives in the database (`baleia_workspace_member_role`, `baleia_effective_space_role`)
  and in `authz.WorkspaceRole`; the API derives `allowed_actions` (`edit_content`,
  `manage_members`, …) from it, and the UI follows those actions.

## Consequences

- A viewer cannot create content even in a space that names them its editor or manager.
- Team owners and members keep what they could do; workspace admins can now lower a member to
  viewer, or share a personal workspace.
- A user who leaves a team leaves its workspaces, whatever role was set for them.

## Current compliance

Workspace roles, personal sharing and the space ceiling are in place (#653), and so are Baleia
service accounts:

- A service account is a user of kind `service_account`: it has workspace roles like a person
  (directly, also in a team's workspace), never the global admin role, and no password.
- It signs in with a Baleia token (an API key) or, linked to an identity provider client, with that
  provider's client-credentials access token. Such a token is also its identity towards per-user
  catalogs ([ADR 0015](0015-per-user-catalog-identity.md)); without one it acts as the
  connection's account, like any user signed in without an identity provider.
- A global admin manages every service account; a workspace admin those created in their
  workspace. An agent can be linked to a service account and then acts with its roles.

- **Identity-provider groups → workspace roles.** An OIDC or LDAP provider's `workspace_mapping`
  binds a directory group to a role in a workspace; each sign-in applies it and drops the group
  roles the member no longer has. It sets the role only: a team's workspace still gets its members
  from the team mapping. A role a workspace admin set wins over a group.

- **MCP follows the roles.** An agent acts with its owner's workspace role: a viewer's agent runs
  read statements in read-only sessions; an editor's or admin's agent may also write (DDL, DML),
  and the catalog manager decides what. The built-in assistant stays read-only.

## Revocation boundary

Authorization changes are immediate at the next protected request. Baleia access tokens carry a
refresh-token family id and the API checks that family against the database on every request; a
global role change, account suspension, password change or logout revokes the relevant family (or
families). The current account role is loaded from the database, so a stale role claim is never
trusted. Workspace membership and workspace-role checks also read current state for each operation.

Personal API keys, BI keys and agent tokens are looked up or checked on every request, so deleting
or revoking one takes effect on the next request, including BI follow and cancel requests. A failed
database check for a session is an unavailable-service error and fails closed; it is not treated as
an authorization success. This is database-backed and therefore applies consistently across API
replicas without session affinity.

## Authorization coverage contract

The backend authorization inventory is maintained in
`internal/api/authz_coverage_test.go`. Every generated API operation and every
hand-registered route must have an entry describing its enforcement kind,
guard calls, actor scope, role plane, resource scope, denial behavior and
action projection. An explicit `none` projection means that the endpoint is
guarded but does not return an action list. The test fails when an operation is added without an entry,
when an entry becomes stale, or when a declared guard disappears from the
handler.

The inventory is a coverage contract, not a second authorization engine. The
named guards and the `internal/authz` checker remain authoritative. In
particular:

- global administration is distinct from workspace data access;
- admin-plane resources use ownership or global-admin checks;
- workspace data access starts with membership and may be narrowed by a space
  role;
- service accounts and agents are authenticated principals and cannot gain a
  human owner's global administrator role;
- invisible resources use the no-existence-oracle behavior, while visible
  resources rejected for insufficient role use \`403\`;
- \`allowed_actions\` and \`global_actions\` are projections for clients, never
  authorization boundaries.

When adding a protected operation, update the coverage entry and add positive
and negative behavioral tests for its resource family before merging.

### Contributor checklist

For every new protected endpoint:

1. Define the minimum global, workspace and space role, plus ownership scope.
2. Run the backend authorization check before loading or mutating sensitive data.
3. Add positive and negative direct-request tests, including a foreign-resource case where relevant.
4. Add an `allowed_actions` or `global_actions` projection only after the backend check exists, and
   test that stale or forged frontend state cannot authorize the request.
5. Update the OpenAPI and closed error-code contract when the response changes.
6. Verify that the frontend gates affordances with action predicates, never role strings.

Run `make test-authz` locally. CI runs the same focused suite (the authorization plane and the
BI-key checks) as a separate regression gate; the direct-request tests run in the full suite.

## Alternatives considered

- **Space roles may raise the workspace role** (as before). Rejected: a space entry would bypass the
  workspace role, and two places would decide the same thing.
- **Removing space roles.** Rejected: restricted spaces are still useful to narrow content.
- **Catalog grants with a read/write level** to stand in for roles. Rejected in #651: data access is
  the catalog manager's.
