-- Linking the cover photo again used to clear its cover mark and give it to no
-- other photo. A possession with no cover drew no picture and was left out of
-- the picture match, the link check and the duplicate check, which compare
-- covers. The earliest linked photo becomes the cover, as in ChooseCover.

-- The policies answer one owner's rows, and are forced on the table's owner
-- too, so a repair of every owner's rows lifts that for this statement.
ALTER TABLE possession_photos NO FORCE ROW LEVEL SECURITY;
UPDATE possession_photos SET is_cover = 1
    FROM (SELECT DISTINCT ON (possession_id) possession_id, photo_id FROM possession_photos ORDER BY possession_id, linked_at, photo_id) earliest
    WHERE possession_photos.possession_id = earliest.possession_id AND possession_photos.photo_id = earliest.photo_id
        AND NOT EXISTS (SELECT 1 FROM possession_photos cover WHERE cover.possession_id = earliest.possession_id AND cover.is_cover = 1);
ALTER TABLE possession_photos FORCE ROW LEVEL SECURITY;
