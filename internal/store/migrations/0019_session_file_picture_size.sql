-- How large a shared picture is as a browser draws it, so a page keeps its
-- place before the bytes arrive. NULL until the server has looked at the
-- file; 0 when it looked and the size cannot be told.
ALTER TABLE session_files ADD COLUMN width_pixels integer;
ALTER TABLE session_files ADD COLUMN height_pixels integer;
