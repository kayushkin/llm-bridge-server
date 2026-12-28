-- A suggestion may now be about a transaction that already has a category:
-- newer models read it again, not told what it has.

-- The category the transaction had when the suggestion was made; NULL when it
-- was Uncategorized. An accept writes only while it still has that category.
ALTER TABLE category_suggestions ADD COLUMN replaces_category_id text COLLATE "C";
ALTER TABLE category_suggestions ADD FOREIGN KEY (owner_principal_id, replaces_category_id)
    REFERENCES categories (owner_principal_id, id);

-- What a decision rests on (vocabulary.go: decisionBases), so a category a
-- person chose can be told from one a program accepted without reading
-- decided_by, which is free text. '' until decided.
ALTER TABLE category_suggestions ADD COLUMN decision_basis text COLLATE "C" NOT NULL DEFAULT '';

-- The policies answer one owner's rows, and are forced on the table's owner
-- too, so a backfill of every owner's rows lifts that for this statement.
ALTER TABLE category_suggestions NO FORCE ROW LEVEL SECURITY;
UPDATE category_suggestions
    SET decision_basis = CASE WHEN decided_by LIKE 'best guess%' THEN 'best_guess' ELSE 'person' END
    WHERE status IN ('accepted', 'edited', 'rejected');
ALTER TABLE category_suggestions FORCE ROW LEVEL SECURITY;
