-- Moves the Polaris schema of an environment created with Polaris 1.6 (version 4)
-- to version 6, which 1.10 requires. Steps in docs/development.md.
BEGIN;
SET search_path TO polaris_schema;
ALTER TABLE events ALTER COLUMN catalog_id DROP NOT NULL;
DROP INDEX IF EXISTS idx_locations;
CREATE INDEX idx_locations
    ON entities USING btree (realm_id, catalog_id, location_without_scheme)
    WHERE location_without_scheme IS NOT NULL;
UPDATE version SET version_value = 6 WHERE version_key = 'version';
COMMIT;
