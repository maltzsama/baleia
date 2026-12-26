-- One statement per line. Excerpted and adapted from SQE v0.59.1
-- (https://github.com/schubergphilis/sqe), Copyright The SQE Authors, Apache
-- License 2.0 (the same license text as this repository's LICENSE).
-- SQE accepts these; sqlglot keeps them as an opaque command, so the statement
-- splits but has no structure (#1444). A line that starts to fail the test
-- belongs in accepted.sql.
CALL system.rewrite_data_files(table => 'analytics.events')
CALL system.expire_snapshots(table => 'analytics.events', retain_last => 3)
CALL system.reproject_column_tags(namespace => 'sales')
EXPLAIN SELECT * FROM orders WHERE amount > 100
EXPLAIN ANALYZE SELECT dept_id, COUNT(*) FROM employees GROUP BY dept_id
ALTER TABLE ns.orders SET TBLPROPERTIES ('write.update.mode' = 'merge-on-read')
ALTER TABLE analytics.events CREATE BRANCH dev_2026_05
SHOW CATALOGS
SHOW GRANTS ON sales
GRANT SELECT ON sales TO ROLE analyst ROWS WHERE region = 'EU'
