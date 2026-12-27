---
sidebar_position: 5
description: "Monitor Trino from Baleia: cluster load, running queries and Iceberg table health, with per-table maintenance so your lakehouse tables stay in good shape."
---

# Monitoring and maintenance

**Monitoring** shows, per engine, the cluster load, the queries running on it and the health of Iceberg tables. It covers Trino. It does not cover [SQE](../sqe.md).

## Cluster

Workers, running, queued and blocked queries, and memory, sampled by a poller and drawn over time. Three charts share the selected time range and the same time axis: queries, memory used (as a percentage of the engine's total) and active workers, each on its own value axis. A snapshot where the engine did not report memory is a gap in the memory line, never a zero. With [workload management](workload.md) on, the same samples can hold back non-interactive runs while the cluster is saturated ([adaptive admission](workload.md#adaptive-admission-trino)).

## Poll intervals

Two pollers feed Monitoring: one samples the cluster (workers and running, queued and blocked queries) and one reads the engine's query list. Each runs every 30 seconds until an admin changes it in **Settings → Monitoring**, where the two intervals are set apart. An interval is a whole number of seconds from 5 to 600; the page shows the bounds and rejects a value outside them.

A change applies from the next cycle and needs no restart: saving moves the Temporal schedules, and nothing is saved if that fails. A longer interval lowers the load on the coordinator and gives the charts fewer points. It also slows [adaptive admission](workload.md#adaptive-admission-trino), which decides from the latest cluster sample. A shorter one gives faster charts and a faster gate, at the cost of more requests to the coordinator.

## Queries

The queries on the engine, filterable by state and text, with their detail: SQL, user, timings and statistics. You can cancel your own queries from here, and an admin can cancel anyone's. That cannot be undone: the query is stopped on the engine, its user gets an error instead of the results, and the cancellation is audited (best effort, like every audit event).

## Links

The view is in the address: engine, tab, time range and the filters you applied, so a reload or a shared link opens the same view and Back and Forward walk through it. The same holds for the connection, engine, metric, model, docs, content search, trash and audit lists. Typing in a list's search replaces the entry instead of adding one per character; on Monitoring, a search is saved in the address when you apply it with Enter or Search, and applying it replaces the current entry. A value a link carries that does not exist (or that you may not use, such as everyone's queries) is ignored. Only non-sensitive filters are written; the audit link carries the actor and request id you filtered by, and never an event's contents.

## Table health

**Table health** lists the tables of source catalogs whose connection is an Iceberg catalog: Polaris, Iceberg REST, Nessie, Lakekeeper and Unity. Baleia reads those tables' metadata from the catalog itself.

A **Glue** catalog bound with the Iceberg connector is listed too. Glue tells Baleia which of its tables are Iceberg tables, and the engine that binds the catalog reads each one's metadata tables (`$snapshots`, `$refs`, `$properties`) in a read-only session. The catalog needs an enabled binding on an engine that supports Iceberg maintenance. Its Hive and Delta Lake catalogs, and their tables, are not listed. A pass reads at most `BALEIA_TABLE_HEALTH_MAX_ENGINE_TABLES` tables of such a catalog, in database and table order. The tables past the limit are skipped and the worker logs how many: raise the limit to cover them.

A **Hive Metastore** catalog bound with the Iceberg connector is listed the same way. Baleia does not read a Hive Metastore directly, so it takes the catalog's tables from its metadata snapshot, which the metadata sync reads through the same engine: the engine lists the metastore's Hive and Delta Lake tables there too, but gives columns only to its Iceberg tables, and only those are read. A table created after the last sync gets health once the next sync has seen it. The binding, the read-only session and the table limit are the same as for Glue.

A catalog is marked **read-only** when its connection kind promises no writes (Unity) or an administrator asserted its credentials are read-only. Baleia still analyzes its tables, but the maintenance buttons are disabled and no run, manual or automatic, starts on it. For each table it shows:

- **Size and files:** snapshots, data and delete files, size and commits per hour.
- **Freshness:** the oldest snapshot.
- **Maintenance:** what is due, its mode and the last maintenance.

A health pass refreshes these numbers on a schedule; **Analyze now** runs one for a catalog at once. **Configure** on a table opens its [maintenance page](#table-maintenance). Below the table, the maintenance runs can be filtered by trigger (automatic, manual, dry run) and operation.

## Table maintenance

Iceberg tables need upkeep: small files pile up, snapshots accumulate, and failed writes leave orphan files. Baleia maintains each table with its own **parameters**, because a batch table and a streaming (CDC) table need very different care. Set them on the table's **Maintenance** page: **Configure** in **Monitoring → Table health**, or a table in the catalog's **Maintenance** tab (**Connections → Catalogs**).

### Mode

| Mode                 | What rounds do                                                                             |
| -------------------- | ------------------------------------------------------------------------------------------ |
| Managed              | Run the operations that are due on this table                                              |
| Off                  | Skip the table; **Run now** still works                                                    |
| Maintained elsewhere | Never run anything: another system maintains the table, and Baleia only reports its health |

The **writer commit interval** tells Baleia how often the table's writer commits. Operations that delete files keep a margin above it, so they never race a write in progress.

### Operations

| Operation           | What it does                                           | Triggers                                                  |
| ------------------- | ------------------------------------------------------ | --------------------------------------------------------- |
| Optimize            | Rewrites small files and folds in delete files         | share of small files; number of delete files (Iceberg v2) |
| Optimize manifests  | Rewrites the manifest files                            | number of manifests                                       |
| Expire snapshots    | Drops old snapshots; time travel to them stops working | number of snapshots; age of the oldest                    |
| Remove orphan files | Deletes files no snapshot references                   | none: it runs when its maximum interval passes            |

Each operation also has:

- **Schedule:** a minimum interval (do not run more often), an optional maximum interval (run at least this often, even without a trigger), an optional time window and a timeout.
- **Conflict behavior:** what to do on a commit conflict, either retry with backoff (30 s, 2 min, 5 min) or give up and report.
- **Its own parameters:**
  - Optimize: target file size, a partition filter, files to skip by age, and a sort order.
  - Expire snapshots: retention and the snapshots to keep.
  - Remove orphan files: the age of the files.

New parameters start from what the table already declares in its Iceberg properties.

### Rounds

After each health pass, a round runs **at most one operation per table**:

1. Operations past their maximum interval go first.
2. Then come the triggered ones, in priority order: optimize, optimize manifests, expire snapshots, remove orphan files.

The table's **plan** shows what a round would do now and why: what fired, what is blocked and by what. **Dry run** records that plan without running it, and **Run now** runs the next due operation or the one you pick. The catalog's **Maintenance** tab (**Connections → Catalogs**) lists every table with parameters and its next step. The number of runs at once across catalogs is capped by `BALEIA_MAINTENANCE_MAX_CONCURRENT_RUNS`.

### Retention floor

Trino refuses retentions shorter than its catalog's minimum, which is 7 days by default. On catalogs Baleia manages, it sets that minimum to `BALEIA_ICEBERG_MAINTENANCE_MIN_RETENTION` (1 hour by default). The floor that applies is always the one the engine has loaded: until a catalog is reconciled after a change, its old floor applies. Adopted and native catalogs keep Trino's 7 days.
