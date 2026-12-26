-- One statement per line. Excerpted and adapted from SQE v0.59.1
-- (https://github.com/schubergphilis/sqe), Copyright The SQE Authors, Apache
-- License 2.0 (the same license text as this repository's LICENSE).
-- From docs/site/book/src/sql-reference and features. sqlglot structures all of these.
SELECT customer_id, SUM(amount) AS total FROM orders WHERE order_date >= '2024-01-01' GROUP BY customer_id HAVING SUM(amount) > 1000 ORDER BY total DESC LIMIT 10
SELECT filter(ARRAY[1, 2, 3, 4], x -> x > 2)
SELECT reduce(ARRAY[1, 2, 3, 4], 0, (s, x) -> s + x, s -> s)
SELECT * FROM analytics.events FOR VERSION AS OF 8472810294831234567
SELECT * FROM analytics.events FOR VERSION AS OF 'dev_2026_05'
SELECT * FROM analytics.events FOR TIMESTAMP AS OF TIMESTAMP '2026-01-01 00:00:00'
SELECT * FROM analytics.events FOR SYSTEM_TIME AS OF 1700000000000
SELECT snapshot_id, committed_at FROM s3tables.sales."orders$snapshots"
SELECT * FROM analytics.events$history
SELECT * FROM table_snapshots('analytics', 'events')
CREATE TABLE events (id BIGINT, payload VARIANT, occurred_at TIMESTAMP(6), user_id BIGINT) PARTITIONED BY (day(occurred_at), bucket(16, user_id))
CREATE OR REPLACE TABLE analytics.summary AS SELECT region, SUM(revenue) AS total FROM sales GROUP BY region
CREATE OR REPLACE VIEW analytics.recent_events AS SELECT * FROM analytics.events WHERE occurred_at >= now() - INTERVAL '7' DAY
MERGE INTO target USING source ON target.id = source.id WHEN MATCHED THEN UPDATE SET value = source.value WHEN NOT MATCHED THEN INSERT (id, value) VALUES (source.id, source.value)
MERGE INTO target USING source ON target.id = source.id WHEN MATCHED THEN UPDATE SET * WHEN NOT MATCHED THEN INSERT *
DELETE FROM orders WHERE customer_id IN (SELECT id FROM blacklist)
USE cat.sch
SHOW TABLES
DESCRIBE analytics.events
SET SESSION a = 1
