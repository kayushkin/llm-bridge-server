-- The server now reads the size of a shared video as well as a picture's. A
-- video shared since 0019 says 0, which means "looked at, and cannot be told",
-- though nobody looked: NULL has it read once, as those shared before it are.
UPDATE session_files SET width_pixels = NULL, height_pixels = NULL WHERE media_type LIKE 'video/%';
