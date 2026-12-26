-- One statement per line. Excerpted and adapted from SQE v0.59.1
-- (https://github.com/schubergphilis/sqe), Copyright The SQE Authors, Apache
-- License 2.0 (the same license text as this repository's LICENSE).
-- SQE accepts these; the dialect cannot read them, so a script that holds one
-- cannot be split and the editor refuses it, as before #1442. A line that starts
-- to fail the test belongs in accepted.sql or opaque.sql.
INSERT INTO places VALUES (1, X'0101000000000000000000F03F0000000000000040', NULL)
SELECT * FROM ns.t FOR INCREMENTAL BETWEEN SNAPSHOT 100 AND SNAPSHOT 105
FROM orders |> WHERE order_date >= DATE '2026-01-01' |> AGGREGATE SUM(amount) AS total_spent GROUP BY customer_id
CHECK ACCESS SELECT ON analytics.events FOR USER "alice"
DENY SELECT ON sales_wh.acdemo.orders TO USER dave
