---
sidebar_position: 7
description: "Administer Baleia: workspaces, teams and roles, OIDC or LDAP sign-in, API keys, service accounts, platform health and the audit trail of operations."
---

# Administration

**Settings** holds the administration pages, grouped as Platform, Access and Activity. The rail shows Settings only to someone who can open at least one of them. Your own profile, password and API keys are under your avatar → **Profile**.

## Platform

- **System:** the state of every platform component, each probed on its own, so a slow dependency shows as unknown rather than failing the page:
  - **Infrastructure:** the database, Temporal, object storage and mail.
  - **Engines and catalogs:** the engines, the bindings, the catalog-store plugin, metadata syncs and reconciliation.
  - **Background work:** the recurring schedules and the audit export.
- **Assistant:** the optional [assistant](../assistant.md): provider, model and limits.
- **Workload:** each engine's queues and capacities, and the rules that classify runs ([workload management](workload.md)).

## Access

- **Identity:** OIDC and [LDAP](../ldap.md) providers. Users sign in locally until a provider is added. Provider secrets are written once and never shown again. **Test configuration** in the provider form runs the checks on what is typed, OIDC or LDAP, before it is saved (for LDAP, give a username to look up to check the user search; nobody signs in). Each failed or skipped check says what to fix, and editing a tested setting clears the result. Enabling a provider that has not passed a test shows a warning but is still allowed, since some directories cannot be reached during setup. To test an edit of a saved provider, leave the secret empty to use the stored one; if you change the issuer, the directory URL, its CA or STARTTLS, the stored secret is not sent to the new address and you enter it again. Baleia reaches an OIDC issuer (discovery, signing keys, token endpoint) and an LDAP server through the same SSRF-safe dialer as connections ([ADR 0011](../adr/0011-direct-connections-security.md)), so `BALEIA_CONNECTIONS_DENY_CIDRS` and `BALEIA_CONNECTIONS_ALLOW_CIDRS` apply to the provider's addresses; a provider on loopback (a local Keycloak, for example) needs its loopback range removed from the deny list, for development only, and a refused address shows as `connection_denied_network` in the test. Removing a provider suspends and detaches its users; it never deletes them. Each provider maps directory groups, at every sign-in, to the platform role, to teams and to **workspace roles** (`workspace_mapping`: group → workspace and admin/editor/viewer). A workspace role from a group needs team membership for a team's workspace, and a role a workspace admin set wins over it.
- **Users:** invite people, change their [role](../concepts.md#roles), and suspend or reinstate accounts.
  - A global role change revokes every existing session. Access tokens are checked against their
    session on every request, so the change takes effect on the next request on every API replica.
    Workspace membership and workspace-role changes are read from the database on each protected
    operation and therefore have the same immediate boundary.
  - Revoking a personal API key, BI key or agent token takes effect on its next request. A BI
    request is authenticated independently, including every follow and cancel request.
  - Suspension signs the user out everywhere and revokes their API keys. It is reversible: users are never deleted here.
- **Teams:** a team owns shared workspaces. Its owners are admins of those workspaces by default and its members editors. Removing someone from a team removes their access to its workspaces.
- **Workspaces** (workspace menu in the header → **Workspace settings**): each workspace's members, its catalog grants and its default target.
  - **Roles** ([ADR 0016](../adr/0016-access-layers-and-workspace-roles.md)): a **viewer** sees content and runs queries (saved, Explore and ad-hoc SQL); an **editor** also creates and edits saved queries and scripts, metrics, semantic models and docs, and retrievers; an **admin** also manages members, catalogs, the default target, spaces and settings. A global admin is an admin of every workspace.
  - **Members:** a shared workspace's members are its team's members; team owners are admins and members editors until a workspace admin sets another role. A personal workspace belongs to its owner, who can share it with anyone by e-mail, with a role. Space roles can only narrow a member's role inside a space, never raise it.
  - **Grants:** granting a catalog links it to the workspace, so only the workspace's members reach it. Inside the catalog, what each member may read or write is decided by the catalog manager, or by the connection's service account; what they may do in Baleia depends on their role. Revoking the catalog used as the default target clears it.
  - **Deletion:** deleting a shared workspace removes its spaces, content and grants. Personal workspaces cannot be deleted.
- **Service accounts** (**Settings → Service accounts**): non-human principals for agents and integrations ([ADR 0016](../adr/0016-access-layers-and-workspace-roles.md)). A global admin creates them anywhere; a workspace admin creates them in their workspace, with a role. They have workspace roles like people (add one to more workspaces from **Members** with its e-mail) and never the global admin role. They sign in with a Baleia token (header `X-Api-Key`, shown once) or, linked to an identity provider client, with that provider's client-credentials access token as `Authorization: Bearer`; that token also reaches catalogs set to per-user identity.
- **Credential use:** each API key and service account token lists when it was created, when it expires (expired and soon-to-expire ones are flagged) and when it was **last used**. The time is approximate: it is written at most once every 5 minutes, per key, whichever API replica served the request, and it never moves back. Only successful sign-ins count. **Never used** means no use was recorded since the key was created (the write is best effort, so a use whose write failed can be missing); **Last use unknown** marks a key created before uses were recorded (before 2026-10-18) that has not been used since, so it may or may not have been used. Only the key's owner sees a personal key, and only those who manage a service account see its tokens. To replace a credential safely: create the new one, update its clients, make a request with the new one and check that it shows a use, check that the old one shows no recent use, then revoke the old one.
- **Agents:** clients of the [MCP server](../mcp.md), bound to workspaces and following their owner's role in each: a viewer's agent only reads, an editor's or admin's may also write; the built-in assistant only reads. An agent's policy can limit it to some of the catalogs granted to those workspaces and to the engines that host them, except [SQE](../sqe.md), which runs no agents. Each agent has tokens, shown once and stored only as a hash. Revoking a token takes effect at once.

Authorization is enforced by the backend. `allowed_actions` on resources and `global_actions` on
`/auth/me` are staleable UI hints, not security boundaries: a direct request is authorized again
using the current account, workspace membership, role, ownership and scope. A resource outside the
caller's visibility returns the same 404-style result as a missing resource; a visible resource
whose action needs a stronger role returns 403. Denied operations are recorded in the audit trail
with their action and reason, without recording credentials or raw authorization internals.

When contributing an endpoint, use this order: define the minimum role and scope; authorize before
sensitive work; add positive, negative and foreign-resource tests; add action projections only
after enforcement; update OpenAPI/error contracts if needed; and use action predicates in the web
client rather than comparing role strings.

## Governance

**Governance** (`/governance`) holds the data policies of the Iceberg REST catalogs: row filters and column masks written in Baleia, published as signed revisions and enforced by Trino ([data policies](../data-policies.md)). It is shown to global admins and to people who can create connections. Its pages are:

- **By object:** one catalog's policies per table, with the `SECURITY DEFINER` views over it. Visible for the catalogs whose connection you own, unless you are a global admin.
- **By subject:** what is filtered and masked for one user, team, identity-provider group, service account or everyone. A user's view leaves out the policies on their identity-provider groups: choose the group to see them.
- **Revisions** (global admins): the published revisions and each engine's active revision, with which one to roll back to.

Publishing is refused with every reason listed, and each publish, rollback and failed publish is audited.

## Attention

The bell in the header lists what needs attention, errors first. It is computed from the current state each time, so an item disappears once fixed; there is no read state and no e-mail. Each item links to the page that fixes it, and everyone sees only what they can act on:

| Item | Meaning |
|---|---|
| Binding error | A catalog binding failed to apply on its engine |
| Metadata sync failed / stale | A catalog's metadata could not be refreshed, or is older than expected |
| Engine unreachable | An engine does not answer |
| Retriever error | A [retriever](content.md#retrievers) refresh failed |
| Broken lineage | A model or metric points at a table or column that no longer exists ([lineage](data.md#lineage)) |
| Reconcile drift | An engine's catalogs differ from what Baleia manages ([reconciliation](../operations.md#binding-reconciliation)) |
| Schedule missing | A recurring job is not scheduled in Temporal |
| Audit export lagging | The audit export is behind |
| Agent token expiring | An [agent](#access)'s token expires soon |

## Activity

**Audit** is the trail of every security and data operation: who did what, on which resource, and with what outcome. Administrators see everything; other users see their own events and those of workspaces they own. Results are filtered by a time window, actor and resource. [Operations](../operations.md#audit-trail) covers retention and export to external systems.

## Webhooks

Workspace webhooks are managed through the API only. The web app has no screen for them: the workbench is where people work, and a webhook is set up once, by an administrator, for another system. The operations are `GET`, `POST` and `DELETE` on `/workspaces/{id}/webhooks` (`listWebhooks`, `createWebhook` and `deleteWebhook` in `api/swagger.yaml`).

- **Create** with a `url` and the `events` to send (`execution.finished`, `catalog.synced`, `audit` or `*`). The response carries the HMAC `secret` **once**; store it then.
- **Verify** each delivery with the `X-Baleia-Signature` header: `sha256=` followed by the hex HMAC-SHA256 of the raw body under that secret. `X-Baleia-Event` names the event and `X-Baleia-Delivery` the delivery.
- **Delete** to stop deliveries. Its pending and retrying deliveries are deleted with it, and a replacement has a new ID and does not resume them, so wait for the retries you care about to finish first. A webhook cannot be edited: delete it and create another.
- Deliveries retry with backoff and end as `dead` after the last attempt (`baleia_webhook_deliveries_total` in [observability](../observability.md)). `BALEIA_WEBHOOKS_ENABLED` turns the feature off ([configuration](../configuration.md)).

## Connections, catalogs and engines

These live in the **Connections** area, not in Settings:

- **Connections:** what Baleia reaches. The **New connection** wizard asks how you will use a source that supports both ways, **Direct** or **Through a query engine** (neither is preselected, and a source with only one way gets it), then tests the connection, adds catalogs and grants them. Direct creates the source's own engine with it; Through a query engine lists the federated engines that can bind the source and creates none. The choice cannot be changed later. The first step searches providers by name, kind, description and what they do, and links each to its page in these docs (or to the list of providers when it has none); a progress line shows the step you are on and lets you go back to any completed one with what you typed kept. Choosing the same provider again keeps the form, and choosing another one asks before clearing what you entered. When the connection is created the wizard offers **Explore data** and **Write a query** in a workspace that can see its catalogs, and says what is missing when it cannot (no access yet, catalogs not applied, no query engine, no permission to run queries). Edit a connection from its card or its details page, and use **Test changes** to run the checks on what is typed before saving: nothing is saved, stored credentials are combined on the server and never sent back, and editing a field clears the result. If the change moves the connection to another host or address, a stored credential is never sent there: enter the credentials again to test. The list and the details page show the same result, one line per check, with what to fix for a failed one and why a skipped one did not run. The list searches by name, type and host and filters by type. Saving changed settings or credentials applies the connection's managed catalogs to their engines again; one that cannot be applied shows as a binding error in Attention. By default only admins create and edit connections (`BALEIA_CONNECTIONS_CREATE`), and connections may not reach private address ranges unless the operator allows them (`BALEIA_CONNECTIONS_ALLOW_CIDRS`, [configuration](../configuration.md)).
- **Catalogs:** each catalog's bindings, metadata sync, access, [maintenance](monitoring.md#table-maintenance) and activity.
- **Engines:** the engines that run SQL, with their bindings and reconciliation. **Register engine** adds a federated engine (Trino, or [SQE](../sqe.md), which is experimental) on its own: pick the kind, name it and fill in its endpoint, with a login and a CA certificate when it needs HTTPS. It creates the connection and the engine together. A Trino engine starts with no catalogs; for SQE you also pick a Polaris connection, and the engine gets the catalogs of that connection. BI tools never reach an engine directly: they go through the BI gateway, which the operator enables ([Install](../install.md#bi-gateway)) and which is gated per workspace. See [Open in a BI tool](data.md#open-in-a-bi-tool).

Destructive actions in all of these ask for confirmation and say what will be affected first.

### Who the catalog manager sees

A catalog linked to a workspace is reachable by its members only. Inside it, the catalog manager decides what each one may read and write ([ADR 0015](../adr/0015-per-user-catalog-identity.md)):

- **Per-user identity.** On Polaris, Unity, Lakekeeper and Iceberg REST connections, turn on **Per-user identity** once the catalog manager trusts the identity provider Baleia signs users in with. Each user then reaches the manager with their own token, and the manager's grants apply to them. Users signed in without an identity provider (local or LDAP accounts), and background work such as retrievers and maintenance, act as the connection's own account. A user whose identity-provider session ended is refused until they sign in again; they never act as the connection's account.
- **Connection account for every user.** With the setting off, and on Glue, Hive Metastore and Nessie, which cannot authorize users, every user acts as the connection's account. The connection card says so.

For Polaris, the manager trusts the provider with `polaris.authentication.type=external` (or `mixed`) and `quarkus.oidc.*` pointing at the same issuer, maps the principal from a token claim (for example `polaris.oidc.principal-mapper.name-claim-path=preferred_username`), and needs a principal of that name with its grants on principal roles. Roles claimed in the token are not trusted.

Baleia renews each user's token with the refresh token of their sign-in, so it asks for the `offline_access` scope whenever the provider advertises it. The provider must allow offline tokens to Baleia's client and to its users: in Keycloak, users get the `offline_access` realm role through the realm's default roles, and a user without it cannot sign in. Such a sign-in fails with *SSO failed*, and the reason is in the provider's log (Keycloak: `CODE_TO_TOKEN_ERROR`, "Offline tokens not allowed"), not in Baleia's.
