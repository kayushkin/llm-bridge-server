-- An instance no longer says how many sessions may run on it at once. Nothing
-- ever held a session to the number, and a count says little about load: one
-- session building a game takes more of a machine than ten that wait on a
-- person. Where a session starts is decided by its machine's load instead
-- (internal/sessions/placement.go).
ALTER TABLE instances DROP COLUMN max_concurrent_sessions;
