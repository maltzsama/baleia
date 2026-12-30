# 0038. Test databases clone the migrated schema

- Status: Accepted
- Date: 2026-12-31
- Issues: #1605
- Amends: [0020](0020-gorm-store.md): a narrow carve-out for test infrastructure. `internal/testdb`
  may reconstruct a throwaway test database from the schema the versioned migrations already
  produced. Everything else in 0020 stands, including the production store data layer and the
  `PartitionManager` seam.

## Context

[0020](0020-gorm-store.md) forbids handwritten SQL and DDL in the store implementation, with
partitioning as its single carve-out ([0024](0024-cold-storage-and-retention.md)). The store tests
need a freshly migrated database per test. On PostgreSQL that is already solved at the storage
level: `internal/testdb` builds one migrated template and clones it per test with
`CREATE DATABASE ... TEMPLATE`, which copies a migrated database without re-authoring the schema.

MySQL and MariaDB have no storage-level clone (the MySQL clone plugin copies a whole server
instance, not one database). So each test re-runs all 38 migrations from scratch, about 45 seconds
per database. With roughly 230 databases per job, that migration cost dominates the wall clock:
`Store (mysql)` takes about 22 minutes and `Store (mariadb)` about 8.5 minutes, while the same
tests run in about 3 minutes on PostgreSQL.

The obvious alternative — reconstructing the schema from the migrated template database with
`SHOW CREATE TABLE` and replaying it — conflicts with the letter of 0020, which bans `Raw`, `Exec`
and handwritten DDL in the store implementation.

## Decision

1. **`internal/testdb` is outside 0020's "no handwritten SQL/DDL" rule.** As test infrastructure it
   may use `Raw`, `Exec` and the engine's own DDL (`SHOW CREATE TABLE`, `CREATE TABLE`,
   `INSERT ... SELECT`, `GET_LOCK`) to (a) build one migrated template database per process and
   (b) clone that template into each throwaway per-test database.

2. **The models remain the sole schema source of truth.** The template is produced by the
   versioned migrations, which derive from the models, so the clone is a snapshot and restore of
   that product, not a second schema definition maintained by hand. The clone never adds, removes
   or renames tables, columns or constraints; it reproduces what the migrations built. The output
   of `SHOW CREATE TABLE` is read only to replay an identical schema, never to define one.

3. **The carve-out is confined to `internal/testdb`.** The production store data layer
   (`internal/store` and its repositories) and the `PartitionManager` seam stay governed by 0020 and
   0024 exactly as before.

4. **A parity test guarantees equivalence.** A test asserts that a cloned database has the same
   tables, columns, indexes, foreign keys, CHECK constraints, partitions and seed rows as the
   template. Drift between the clone and the template fails the test.

## Consequences

- **Easier:** the MySQL/MariaDB store suites stop re-migrating roughly 230 databases and clone
  instead, so the CI long pole drops from about 22 minutes to a few minutes.
- **Harder:** a test-only exception to 0020 now exists in the code and has to stay contained; the
  parity test becomes responsible for proving the clone is not a second schema source.
- **Must now be true:** no `Raw`, `Exec` or handwritten DDL outside `internal/testdb` and the
  `PartitionManager`; the clone is a faithful copy of the migrated template; the parity test runs
  in CI.

## Current compliance

Implemented in the pull request that closes #1605: `internal/testdb/testdb.go` builds the shared
migrated template and clones it, and the parity test runs with the store suite. A different
mechanism was rejected: `SET GLOBAL innodb_file_per_table=0` makes InnoDB refuse partitioned
tables (error 1478), which breaks the partitioning carve-out in 0024.

## Alternatives considered

- **Keep migrating every test database.** Rejected: it is the current CI bottleneck.
- **Clone with `mysqldump`.** Rejected: adds a shell dependency to the runner and authors the schema
  outside the models, with no parity guarantee.
- **Storage-level clone on MySQL.** Rejected: MySQL has no `CREATE DATABASE ... AS COPY`, and the
  clone plugin clones a whole instance.
- **A pool of reused databases reset with `DELETE` or `TRUNCATE`.** Rejected: `TRUNCATE` is also DDL,
  resetting auto-increment and partitioned tables is fragile, and the upgrade tests that mutate the
  schema make reuse unsafe.
