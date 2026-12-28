-- The link check used to have two answers, so a reader that could not see
-- enough of a crop answered "not the same piece". Links were undone, and
-- questions asked, over crops that were only dark, small or cut off. Every one
-- of its questions the owner has not answered is withdrawn, and each link it
-- undid is put back as its revisions hold it, for the check to judge again.

-- The policies answer one owner's rows, and are forced on the tables' owner
-- too, so a repair of every owner's rows lifts that while it runs.
ALTER TABLE owner_questions NO FORCE ROW LEVEL SECURITY;
ALTER TABLE revisions NO FORCE ROW LEVEL SECURITY;
ALTER TABLE sightings NO FORCE ROW LEVEL SECURITY;
ALTER TABLE possessions NO FORCE ROW LEVEL SECURITY;
ALTER TABLE possession_photos NO FORCE ROW LEVEL SECURITY;
ALTER TABLE photo_reviews NO FORCE ROW LEVEL SECURITY;
ALTER TABLE outfits NO FORCE ROW LEVEL SECURITY;
ALTER TABLE outfit_possessions NO FORCE ROW LEVEL SECURITY;

DO $$
DECLARE
    migration_name constant text := 'migration 0003 of the possessions module';
    withdrawal_reason constant text := 'the link check took a crop that showed too little for a different piece; it judges this link again';
    migrated_at constant bigint := extract(epoch FROM now())::bigint;
    open_question record;
    link jsonb;
    sighting_before jsonb;
BEGIN
    FOR open_question IN
        SELECT owner_questions.*, sightings.status AS sighting_status, sightings.photo_review_id
        FROM owner_questions JOIN sightings ON sightings.id = owner_questions.sighting_id
        WHERE owner_questions.asked_by = 'link_check' AND owner_questions.answered_at = 0
        ORDER BY owner_questions.seq
    LOOP
        -- A question whose first act was to undo the link carries no keep_link
        -- choice. Its revisions were written in its own transaction.
        IF strpos(open_question.choices, '"keep_link"') = 0 THEN
            SELECT record::jsonb INTO sighting_before FROM revisions
                WHERE record_id = open_question.sighting_id AND revisions.changed_at = open_question.asked_at
                ORDER BY id DESC LIMIT 1;
            SELECT record::jsonb INTO link FROM revisions
                WHERE record_id = sighting_before->>'possession_id' AND revisions.changed_at = open_question.asked_at
                    AND record::jsonb->>'table' = 'possession_photos' AND record::jsonb->>'sighting_id' = open_question.sighting_id
                ORDER BY id DESC LIMIT 1;
            CONTINUE WHEN link IS NULL OR open_question.sighting_status <> 'proposed' OR NOT EXISTS (
                SELECT 1 FROM possessions WHERE id = link->>'possession_id' AND deleted_at = 0);

            INSERT INTO possession_photos (owner_principal_id, possession_id, photo_id, box_left, box_top, box_right, box_bottom, is_cover, sighting_id, linked_by, linked_at)
                VALUES (open_question.owner_principal_id, link->>'possession_id', link->>'photo_id', (link->>'box_left')::double precision, (link->>'box_top')::double precision,
                    (link->>'box_right')::double precision, (link->>'box_bottom')::double precision, 0, open_question.sighting_id, link->>'linked_by', (link->>'linked_at')::bigint)
                ON CONFLICT (possession_id, photo_id) DO NOTHING;
            INSERT INTO revisions (owner_principal_id, record_id, record, changed_by, changed_at)
                SELECT owner_principal_id, id, (jsonb_build_object('table', 'sightings') || to_jsonb(sightings))::text, migration_name, migrated_at FROM sightings WHERE id = open_question.sighting_id;
            UPDATE sightings SET status = sighting_before->>'status', possession_id = sighting_before->>'possession_id', same_as_sighting_id = sighting_before->>'same_as_sighting_id',
                    decided_by = sighting_before->>'decided_by', decided_at = (sighting_before->>'decided_at')::bigint
                WHERE id = open_question.sighting_id;
            -- The check wrote the outfit's revision only when it took the piece
            -- out of the outfit.
            INSERT INTO outfit_possessions (owner_principal_id, outfit_id, possession_id, position)
                SELECT outfits.owner_principal_id, outfits.id, link->>'possession_id',
                    (SELECT COALESCE(MAX(position) + 1, 0) FROM outfit_possessions WHERE outfit_id = outfits.id)
                FROM photo_reviews JOIN outfits ON outfits.id = photo_reviews.outfit_id
                WHERE photo_reviews.id = open_question.photo_review_id AND outfits.deleted_at = 0
                    AND EXISTS (SELECT 1 FROM revisions WHERE record_id = outfits.id AND revisions.changed_at = open_question.asked_at)
                ON CONFLICT (outfit_id, possession_id) DO NOTHING;
        END IF;

        INSERT INTO revisions (owner_principal_id, record_id, record, changed_by, changed_at)
            SELECT owner_principal_id, id, (jsonb_build_object('table', 'owner_questions') || to_jsonb(owner_questions))::text, migration_name, migrated_at FROM owner_questions WHERE id = open_question.id;
        UPDATE owner_questions SET answer_text = 'withdrawn: ' || withdrawal_reason, resolution = '{"action":"withdrawn","explanation":"' || withdrawal_reason || '"}', answered_by = migration_name, answered_at = migrated_at
            WHERE id = open_question.id;
        -- As when an answer closes a review's last open decision.
        UPDATE photo_reviews SET status = 'done', finished_at = migrated_at
            WHERE id = open_question.photo_review_id AND status = 'waiting_for_owner' AND NOT EXISTS (
                SELECT 1 FROM owner_questions JOIN sightings ON sightings.id = owner_questions.sighting_id
                WHERE sightings.photo_review_id = photo_reviews.id AND owner_questions.answered_at = 0 AND owner_questions.purpose = 'decision');
    END LOOP;
END $$;

ALTER TABLE owner_questions FORCE ROW LEVEL SECURITY;
ALTER TABLE revisions FORCE ROW LEVEL SECURITY;
ALTER TABLE sightings FORCE ROW LEVEL SECURITY;
ALTER TABLE possessions FORCE ROW LEVEL SECURITY;
ALTER TABLE possession_photos FORCE ROW LEVEL SECURITY;
ALTER TABLE photo_reviews FORCE ROW LEVEL SECURITY;
ALTER TABLE outfits FORCE ROW LEVEL SECURITY;
ALTER TABLE outfit_possessions FORCE ROW LEVEL SECURITY;
