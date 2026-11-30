-- Text sorts byte by byte, as SQLite's BINARY collation did in the standalone
-- bridge, so the conversation list comes back in the order it always did.
ALTER TABLE conversations ALTER COLUMN name TYPE text COLLATE "C";
