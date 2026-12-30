---
sidebar_position: 4
description: "The four ideas behind Baleia: where credentials point, what runs SQL, where data lives and how it reaches an engine, plus workspaces, spaces and roles."
---

# Concepts

Baleia keeps four ideas apart: where credentials point, what runs SQL, where data lives, and how that data becomes visible to an engine ([ADR 0002](adr/0002-connections-engines-catalogs-bindings.md)). Access and saved work sit on top of them.

## Connections

A **connection** is a provider kind with an endpoint and its credentials. It can point at a catalog manager (Polaris, Nessie, Lakekeeper, Iceberg REST, Unity, AWS Glue, Hive Metastore), a database (PostgreSQL, MySQL/MariaDB, SQL Server, Oracle, ClickHouse, SQLite, Arrow Flight SQL) or a query engine (Trino, or [SQE](sqe.md), experimental). A connection to a data source has one access mode, `direct` or `federated`, chosen when it is created and never changed; a query-engine connection is not a data source and has none.

Credentials are sealed with `BALEIA_ENCRYPTION_KEY` before they are stored, and every outbound connection goes through the same network policy ([ADR 0011](adr/0011-direct-connections-security.md)). [Connections](connections.md) lists each kind and its fields.

## Engines

An **engine** runs SQL and is backed by one connection. There are two classes:

- **Federated** engines host catalogs that come from other connections. Trino is one. [SQE](sqe.md) (experimental) is the other: it takes the catalogs of one Polaris connection.
- **Direct** engines run SQL on their own connection: PostgreSQL, MySQL/MariaDB, SQL Server, Oracle, ClickHouse, SQLite and Arrow Flight SQL.

A direct engine is created together with its `direct` connection, in one transaction, and takes the connection's name; it is never registered separately. A federated engine is registered on its own from the **Engines** page, before any data source, and may have no catalogs at first. A `federated` data-source connection then names one or more registered federated engines and creates no engine of its own. SQE is different: you choose its Polaris connection when you register it. To reach one server both ways, register two connections.

## Catalogs

A **catalog** is a logical container of data: an Iceberg warehouse in a catalog manager, or a database. It belongs to a connection and does not depend on the engine that queries it. Baleia keeps a snapshot of each catalog's metadata (schemas, tables, columns), refreshed on a schedule, for browsing and autocomplete.

A Polaris catalog is registered in Baleia once: no other Polaris catalog, on the same connection or on another one to the same server, may use its warehouse ([how they are compared](operations.md#registering-a-polaris-catalog-once)). Other kinds of connection may register several catalogs on one warehouse, unless one of them has [data policies](data-policies.md).

## Bindings

A **binding** makes a catalog visible inside an engine, under an engine-side name. It has one of three modes:

| Mode | Meaning |
|---|---|
| `managed` | Baleia created the catalog in the engine (for Trino, through the catalog-store plugin) and keeps it in sync |
| `adopted` | The catalog already existed in the engine; Baleia uses it but does not change it |
| `native` | A direct engine's own databases |

When you run a query you pick a **target**: a binding and, optionally, a schema.

## Workspaces

A **workspace** is where people run queries. It is **personal** (yours) or **shared** (owned by a team). Catalogs are **granted** to a workspace, which links them to its members, and a workspace can set a default target. A grant carries no read or write level: the catalog manager decides that per user. Members see only what their workspace was granted.

**Teams** group users. A team owns shared workspaces, and its members are owners or members of the team.

## Roles

Each user has a global role, **admin** or **member**. Admins manage connections, engines, users and the platform. Members work in the workspaces they belong to.

Access has three layers ([ADR 0016](adr/0016-access-layers-and-workspace-roles.md)):
- **Workspace → catalog:** a catalog linked to a workspace is reachable by its members only.
- **Catalog → data:** inside it, the catalog manager decides what each user may read or write ([ADR 0015](adr/0015-per-user-catalog-identity.md)).
- **Baleia roles → features:** in each workspace a member is a **viewer** (sees content, runs queries), an **editor** (also creates and edits content) or an **admin** (also manages the workspace). A shared workspace's members come from its team; a personal workspace can be shared by e-mail. A space role can only narrow the workspace role inside that space.

The interface shows only the actions the server allows, from each resource's allowed actions.

## Spaces and content

Saved work is **content**: saved queries, metrics and semantic models ([ADR 0013](adr/0013-content-model.md)).

- **Spaces:** each item lives in a space of a workspace. A space is visible to the whole workspace or restricted to its members, with viewer or editor roles.
- **Slugs and versions:** each item has a portable slug and an append-only version history. Deleted items go to the trash and can be restored.
- **Bundles:** content moves between Baleia instances as a bundle. Importing one creates or updates items by slug and never deletes what the bundle omits.

## Executions

Running SQL creates an **execution**. The worker runs the statements in one engine session, stops at the first error, and stores each statement's result as an Arrow file in object storage. The web app reads that file in pages. [Architecture](architecture.md#how-a-query-runs) walks through a run.

With [workload management](guides/workload.md) on, each execution gets a **workload class** (`interactive`, `heavy` or `background`) and may first wait in its engine's queue for that class; it is then `queued` until a slot frees. With it off, no class is recorded and runs start at once.
