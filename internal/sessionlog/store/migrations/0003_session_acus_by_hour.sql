-- The highest session_cost total_acu seen in the hour, beside the dollars, for
-- a harness that bills in ACUs (Devin). NULL when the hour held no session_cost
-- event that carried ACUs.
ALTER TABLE session_usage_by_hour ADD COLUMN session_acu_total double precision;
