-- Text sorts byte by byte, as SQLite's BINARY collation did in the standalone
-- store, so a list comes back in the order it always did, whatever the
-- database's own collation.
ALTER TABLE namespaces ALTER COLUMN name TYPE text COLLATE "C";
ALTER TABLE short_names ALTER COLUMN namespace TYPE text COLLATE "C";
ALTER TABLE short_names ALTER COLUMN path TYPE text COLLATE "C";
