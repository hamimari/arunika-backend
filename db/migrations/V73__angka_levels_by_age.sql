-- V73: Hitung Benda levels are grouped by recommended age instead of
-- stages ("Tahap"), and free access is a per-level toggle.
-- * Level content: "stage" (1–4) becomes "age" (3–6) in every draft and
--   version, so old versions read the same way.
-- * angka_levels.is_free: set by a publisher, not versioned. Every level
--   starts paid; the derived "first level of the starting stage" rule is gone.
-- * angka_sessions.stage_completed is renamed age_group_completed.
-- * angka_stages is dropped. angka_child_settings stays but is no longer read
--   (Pengaturan Angka is removed for now).
-- * "Tersebar sampai 15" moves before "Kotak sepuluh sampai 20", so the
--   age-6 ranges don't go back from 20 to 15.

UPDATE angka_levels
SET draft = (draft - 'stage') || jsonb_build_object('age', LEAST(GREATEST((draft->>'stage')::int, 1), 4) + 2)
WHERE draft ? 'stage';

UPDATE angka_level_versions
SET content = (content - 'stage') || jsonb_build_object('age', LEAST(GREATEST((content->>'stage')::int, 1), 4) + 2)
WHERE content ? 'stage';

ALTER TABLE angka_levels ADD COLUMN is_free BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE angka_sessions RENAME COLUMN stage_completed TO age_group_completed;

DROP TABLE angka_stages;

DO $$
DECLARE
    moving   uuid;
    from_pos int;
    to_pos   int;
BEGIN
    SELECT id, sort_order INTO moving, from_pos
    FROM angka_levels WHERE draft->>'name' = 'Tersebar sampai 15' ORDER BY sort_order LIMIT 1;
    SELECT sort_order INTO to_pos
    FROM angka_levels WHERE draft->>'name' = 'Kotak sepuluh sampai 20' ORDER BY sort_order LIMIT 1;
    IF moving IS NULL OR to_pos IS NULL OR from_pos <= to_pos THEN
        RETURN;
    END IF;
    UPDATE angka_levels SET sort_order = sort_order + 1
    WHERE sort_order >= to_pos AND sort_order < from_pos;
    UPDATE angka_levels SET sort_order = to_pos WHERE id = moving;
END $$;
