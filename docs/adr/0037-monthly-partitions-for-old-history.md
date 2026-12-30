# 0037. Monthly partitions for old history

- Status: Accepted
- Date: 2026-12-30
- Issues: #1599

## Context

Decision 11 of [ADR 0026](0026-daily-partitions-and-retention-cadence.md) has migration 14 create
one partition per day of history. On PostgreSQL 18 with default settings (about 6400 lock slots)
and 1110 daily partitions:

- Creating the foreign key from `query_statements` to `query_executions` fails with
  `out of shared memory`, because validating it plans against every partition and all its indexes.
- Any query on `query_executions` that cannot prune (by id, for example) locks 11112 relations.

Splitting the partition DDL into smaller transactions is therefore not enough: the number of
partitions has to stay small.

## Decision

This amends decision 11 of ADR 0026.

- A backend says so with `Capabilities().LocksEveryPartition` (PostgreSQL and GaussDB). The
  migration asks that, never the dialect name. Other backends keep daily partitions.
- There, migration 14 creates one partition per month from the oldest row's month up to the month
  that holds the day 46 days ago (the default retention window of 45 days plus the grace of 1),
  and one per day from that month on.
- Each table still converts in one transaction: converted or untouched. A table that is already
  converted is only extended by day, from yesterday or from where its partitions end.
- Foreign keys of the old shape are dropped one transaction each, and only while a partitioned
  table they touch is still plain.
- A partition is dropped only when the manifest of every day it spans verifies, and
  `BALEIA_PRUNE_MAX_PARTITIONS` counts days. A run drops at least one partition.
- A new cold cursor starts on the 1st of the oldest row's month, so every day of the first monthly
  partition gets a manifest. Migration 14 and the cold offload ship in the same release (0.8.0),
  so no cursor predates the migration.
- The retention backlog gauge measures from the start of the last day of the oldest partition, so a
  month still partly inside the window is not a backlog.

## Consequences

- No lock setting has to be raised to upgrade a long history.
- Old months are dropped whole: during the drain, rows of a month can outlive the window by up to
  a month. With a window longer than 46 days, each monthly partition is dropped only once its whole
  month is past it.
- A database already converted to daily partitions keeps them. One that an earlier release left half
  converted, with a long history already daily, may still need the lock limit raised to finish.

## Current compliance

Complete.

## Alternatives considered

- **Daily partitions, created in several transactions.** Rejected: the foreign keys and the queries
  that cannot prune still run out of locks, and a failure would leave a table half converted.
- **Tell operators to raise `max_locks_per_transaction`.** Rejected: it needs a server restart, the
  number to set grows with every day of history, and queries need it long after the upgrade.
- **Daily partitions for the oldest row's partial month.** Rejected: a deployment that opted out of
  the offload gate and later configures a cold bucket would start offloading in the middle of a
  monthly partition.
