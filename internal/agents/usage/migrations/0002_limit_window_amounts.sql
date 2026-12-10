-- A window counted in units rather than only a percent (Devin's ACUs per
-- billing cycle): how much is used, the limit, and the unit they are in. NULL
-- for a window the provider reports as a percent alone.
ALTER TABLE limit_snapshots ADD COLUMN used_amount double precision;
ALTER TABLE limit_snapshots ADD COLUMN limit_amount double precision;
ALTER TABLE limit_snapshots ADD COLUMN unit text;
