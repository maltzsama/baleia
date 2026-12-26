-- One statement per line. Excerpted and adapted from SQE v0.59.1
-- (https://github.com/schubergphilis/sqe), Copyright The SQE Authors, Apache
-- License 2.0 (the same license text as this repository's LICENSE).
-- SQE accepts these and sqlglot's DuckDB parser refuses them, so the generic
-- parser reads them. A line that starts to fail the test no longer needs that.
SHOW TABLES IN analytics.events
SELECT :day
