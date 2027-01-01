-- A script handed a command after options of its own, such as one that runs a
-- command on a build machine, gave its own name to every step it ran. The
-- sessions with a step named after a script are read again, as in 0004.
UPDATE session_time_profiles SET session_last_active = 'epoch', profiled_at = 'epoch'
WHERE session_id IN (SELECT session_id FROM session_time_steps WHERE command_name LIKE 'scripts/%');
