-- Text sorts byte by byte, as SQLite's BINARY collation did in the standalone
-- multichat, so lists come back in the order they always did, whatever the
-- database's own collation.
ALTER TABLE tags ALTER COLUMN name TYPE text COLLATE "C";
ALTER TABLE contact_tags ALTER COLUMN contact_user_id TYPE text COLLATE "C";
ALTER TABLE conversation_tags ALTER COLUMN room_id TYPE text COLLATE "C";
ALTER TABLE conversation_link_rooms ALTER COLUMN room_id TYPE text COLLATE "C";
ALTER TABLE discord_custom_emoji ALTER COLUMN name TYPE text COLLATE "C";
ALTER TABLE discord_custom_emoji ALTER COLUMN discord_server_id TYPE text COLLATE "C";
ALTER TABLE discord_custom_emoji ALTER COLUMN discord_server_name TYPE text COLLATE "C";
ALTER TABLE discord_custom_emoji_refreshes ALTER COLUMN discord_server_name TYPE text COLLATE "C";
ALTER TABLE reaction_log ALTER COLUMN event_id TYPE text COLLATE "C";
