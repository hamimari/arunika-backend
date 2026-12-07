-- V71: Belajar Angka v1.1 — 4 stages, 16 levels.
--
-- * angka_stages: the 4 stages (name, nominal range, suggested ages).
-- * angka_child_settings: a parent's starting stage (and tracing choice).
-- * angka_question_results: one row per answered question, for weak counts,
--   the parent report and the backoffice accuracy column.
-- * Sessions snapshot the child's weak counts and the distractor objects.
-- * Existing levels carry over (old L1 → L3, L2 → L7, L3 → L12, any more at
--   the end of stage 4) with their ids, so stars and progress stay; the other
--   13 design levels are seeded as drafts without objects.
-- * In-progress v1 sessions are abandoned: the generator changed.
-- * Levels lose is_free: the free level is now the first of the child's
--   starting stage.

CREATE TABLE angka_stages (
    no         SMALLINT PRIMARY KEY CHECK (no BETWEEN 1 AND 4),
    name       TEXT        NOT NULL,
    range_min  SMALLINT    NOT NULL CHECK (range_min BETWEEN 1 AND 20),
    range_max  SMALLINT    NOT NULL CHECK (range_max BETWEEN 1 AND 20),
    age_from   SMALLINT    NOT NULL,
    age_to     SMALLINT    NOT NULL,
    updated_by UUID REFERENCES admin_users(id),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (range_min <= range_max),
    CHECK (age_from <= age_to)
);

INSERT INTO angka_stages (no, name, range_min, range_max, age_from, age_to) VALUES
    (1, 'Sampai 3',     1,  3, 3, 3),
    (2, 'Sampai 5',     1,  5, 3, 4),
    (3, '6 sampai 10',  6, 10, 4, 5),
    (4, '11 sampai 20', 11, 20, 5, 6);

CREATE TABLE angka_child_settings (
    child_id        UUID PRIMARY KEY REFERENCES children(id) ON DELETE CASCADE,
    start_stage     SMALLINT CHECK (start_stage BETWEEN 1 AND 4),
    tracing_enabled BOOLEAN,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE angka_sessions
    ADD COLUMN weak_counts     JSONB NOT NULL DEFAULT '[]',
    ADD COLUMN distractor_ids  JSONB NOT NULL DEFAULT '[]',
    ADD COLUMN stage_completed SMALLINT;

CREATE TABLE angka_question_results (
    session_id    UUID        NOT NULL REFERENCES angka_sessions(id) ON DELETE CASCADE,
    q             SMALLINT    NOT NULL,
    child_id      UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    level_id      UUID        NOT NULL REFERENCES angka_levels(id),
    count         SMALLINT    NOT NULL,
    answer_mode   TEXT        NOT NULL CHECK (answer_mode IN ('pick3', 'pad')),
    first_correct BOOLEAN     NOT NULL,
    review        BOOLEAN     NOT NULL DEFAULT FALSE,
    answered_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (session_id, q)
);

CREATE INDEX idx_angka_results_child ON angka_question_results (child_id, answered_at);
CREATE INDEX idx_angka_results_level ON angka_question_results (level_id, answered_at);

-- ─── The ladder ──────────────────────────────────────────────────────────────

CREATE TEMP TABLE v71_ladder (
    pos INT, stage INT, name TEXT, rmin INT, rmax INT, layout TEXT, mode TEXT,
    dmin INT, dmax INT, review INT
);

INSERT INTO v71_ladder VALUES
    ( 1, 1, 'Berjajar sampai 3',       1,  3, 'row',       'pick3', 0, 0, 0),
    ( 2, 1, 'Tersebar sampai 3',       1,  3, 'scatter',   'pick3', 0, 0, 0),
    ( 3, 2, 'Berjajar',                1,  5, 'row',       'pick3', 0, 0, 0),
    ( 4, 2, 'Pola dadu',               1,  5, 'dice',      'pick3', 0, 0, 0),
    ( 5, 2, 'Tersebar',                1,  5, 'scatter',   'pad',   0, 0, 0),
    ( 6, 2, 'Cari apelnya saja',       1,  5, 'mixed',     'pad',   2, 3, 0),
    ( 7, 3, 'Berjajar sampai 10',      6, 10, 'row',       'pad',   0, 0, 2),
    ( 8, 3, 'Lima dan sisanya',        6, 10, 'two_rows',  'pad',   0, 0, 2),
    ( 9, 3, 'Tersebar sampai 10',      6, 10, 'scatter',   'pad',   0, 0, 2),
    (10, 3, 'Cari bendanya',           1, 10, 'mixed',     'pad',   3, 4, 0),
    (11, 3, 'Melingkar',               1, 10, 'circle',    'pad',   0, 0, 0),
    (12, 4, 'Sepuluh dan lagi',       11, 15, 'ten_frame', 'pad',   0, 0, 2),
    (13, 4, 'Kotak sepuluh sampai 20', 11, 20, 'ten_frame', 'pad',  0, 0, 2),
    (14, 4, 'Dua baris sampai 20',    11, 20, 'two_rows',  'pad',   0, 0, 2),
    (15, 4, 'Tersebar sampai 15',     11, 15, 'scatter',   'pad',   0, 0, 2),
    (16, 4, 'Juara Hitung',           11, 20, 'mixed',     'pad',   4, 5, 0);

-- Existing levels in their order; the first three take positions 3, 7, 12.
CREATE TEMP TABLE v71_map AS
SELECT id,
       CASE rn WHEN 1 THEN 3 WHEN 2 THEN 7 WHEN 3 THEN 12 ELSE 16 + rn - 3 END AS pos
FROM (SELECT id, row_number() OVER (ORDER BY sort_order, id) AS rn FROM angka_levels) o;

-- A design level's draft, with the given objects and feedback.
CREATE FUNCTION pg_temp.v71_draft(l v71_ladder, objects JSONB, feedback JSONB) RETURNS JSONB AS $$
    SELECT jsonb_build_object(
        'name', l.name,
        'stage', l.stage,
        'range', jsonb_build_object('min', l.rmin, 'max', l.rmax),
        'question_count', 10,
        'answer_mode', l.mode,
        'layout', l.layout,
        'distractors', jsonb_build_object('enabled', l.layout = 'mixed', 'min', l.dmin, 'max', l.dmax,
                                          'object_ids', '[]'::jsonb),
        'review', jsonb_build_object('count', l.review,
                                     'min', CASE WHEN l.review > 0 THEN 1 ELSE 0 END,
                                     'max', CASE WHEN l.review > 0 THEN s.range_min - 1 ELSE 0 END),
        'easy_first', TRUE,
        'weak_weighting', TRUE,
        'max_wrong_tries', 2,
        'object_ids', objects,
        'stars', CASE WHEN l.mode = 'pick3' THEN jsonb_build_object('three', 10, 'two', 8)
                      ELSE jsonb_build_object('three', 9, 'two', 7) END,
        'feedback', feedback)
    FROM angka_stages s WHERE s.no = l.stage
$$ LANGUAGE sql STABLE;

-- v1 settings in v1.1 shape: what a carried-over published version keeps
-- playing until it is republished (number pad, no reveal, no extras).
CREATE FUNCTION pg_temp.v71_v1(c JSONB, stage INT) RETURNS JSONB AS $$
    SELECT (c - 'prerequisite_id') || jsonb_build_object(
        'stage', stage,
        'answer_mode', 'pad',
        'layout', CASE c->>'layout' WHEN 'rows' THEN 'row' ELSE COALESCE(c->>'layout', 'scatter') END,
        'distractors', jsonb_build_object('enabled', FALSE, 'min', 0, 'max', 0, 'object_ids', '[]'::jsonb),
        'review', jsonb_build_object('count', 0, 'min', 0, 'max', 0),
        'easy_first', FALSE,
        'weak_weighting', FALSE,
        'max_wrong_tries', 0)
$$ LANGUAGE sql IMMUTABLE;

-- Carried-over levels at a design position: the design's draft, keeping
-- their objects and feedback.
UPDATE angka_levels a
SET draft = pg_temp.v71_draft(l, COALESCE(a.draft->'object_ids', '[]'::jsonb),
                              COALESCE(a.draft->'feedback', '{}'::jsonb)),
    draft_rev = a.draft_rev + 1,
    sort_order = m.pos
FROM v71_map m JOIN v71_ladder l ON l.pos = m.pos
WHERE a.id = m.id;

-- Any further levels go to the end of stage 4 with their own settings.
UPDATE angka_levels a
SET draft = pg_temp.v71_v1(a.draft, 4) || jsonb_build_object(
        'easy_first', TRUE, 'weak_weighting', TRUE, 'max_wrong_tries', 2),
    draft_rev = a.draft_rev + 1,
    sort_order = m.pos
FROM v71_map m
WHERE a.id = m.id AND m.pos > 16;

-- Published versions keep playing as v1 did, now placed in their stage.
UPDATE angka_level_versions v
SET content = pg_temp.v71_v1(v.content, COALESCE(l.stage, 4))
FROM v71_map m LEFT JOIN v71_ladder l ON l.pos = m.pos
WHERE v.level_id = m.id;

-- The rest of the ladder as drafts.
INSERT INTO angka_levels (sort_order, draft)
SELECT l.pos, pg_temp.v71_draft(l, '[]'::jsonb, jsonb_build_object(
           'success', 'Hebat! Benar!',
           'retry', 'Hampir benar!',
           'hint', 'Sentuh {benda} satu per satu sambil menyebut 1, 2, 3…'))
FROM v71_ladder l
WHERE l.pos NOT IN (SELECT pos FROM v71_map);

-- ─── Sessions and progress ───────────────────────────────────────────────────

UPDATE angka_level_progress SET current_session_id = NULL WHERE current_session_id IS NOT NULL;
UPDATE angka_sessions SET status = 'abandoned', updated_at = NOW() WHERE status = 'in_progress';

-- A child who played v1 starts at the stage of the furthest level they
-- reached.
INSERT INTO angka_child_settings (child_id, start_stage)
SELECT p.child_id, MAX(COALESCE(l.stage, 4))
FROM angka_level_progress p
JOIN v71_map m ON m.id = p.level_id
LEFT JOIN v71_ladder l ON l.pos = m.pos
GROUP BY p.child_id
ON CONFLICT (child_id) DO NOTHING;

ALTER TABLE angka_levels DROP COLUMN is_free;

DROP FUNCTION pg_temp.v71_draft(v71_ladder, JSONB, JSONB);
DROP FUNCTION pg_temp.v71_v1(JSONB, INT);
DROP TABLE v71_map;
DROP TABLE v71_ladder;
