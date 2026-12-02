-- V72: Tanya Alam (nature identification) and the generic child badge system.
-- Plan: arunika_app openspec/changes/add-tanya-alam.

-- ── Legacy badges out (V9, V10: tracing / counting, keyed to the parent) ────
DROP TABLE IF EXISTS user_badges;
DROP TABLE IF EXISTS badges;

-- ── New badges: one definition table, earned per child ──────────────────────
CREATE TABLE badges (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code        TEXT        NOT NULL UNIQUE,
    feature     TEXT        NOT NULL,
    title       TEXT        NOT NULL,
    description TEXT        NOT NULL DEFAULT '',
    image_url   TEXT        NOT NULL DEFAULT '',
    rule        JSONB       NOT NULL,
    sort        INTEGER     NOT NULL DEFAULT 0,
    active      BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE child_badges (
    child_id  UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    badge_id  UUID        NOT NULL REFERENCES badges(id)   ON DELETE CASCADE,
    earned_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (child_id, badge_id)
);

INSERT INTO badges (code, feature, title, description, rule, sort) VALUES
    ('nature_insect_10', 'nature', 'Penjelajah Serangga', 'Temukan 10 serangga berbeda.',    '{"type":"nature_group_count","group":"insect","count":10}', 1),
    ('nature_flower_5',  'nature', 'Pencari Bunga',       'Temukan 5 bunga berbeda.',         '{"type":"nature_group_count","group":"flower","count":5}',  2),
    ('nature_bird_5',    'nature', 'Pengamat Burung',     'Temukan 5 burung berbeda.',        '{"type":"nature_group_count","group":"bird","count":5}',    3),
    ('nature_cards_3',   'nature', 'Kartu Nyata',         'Temukan 3 hewan atau tumbuhan dari Kartu Koleksimu.', '{"type":"nature_card_finds","count":3}', 4);

-- ── Consent: Tanya Alam terms are accepted on first open, not at sign-up ────
ALTER TABLE user_consents DROP CONSTRAINT IF EXISTS user_consents_document_check;
ALTER TABLE user_consents
    ADD CONSTRAINT user_consents_document_check
    CHECK (document IN ('TERMS', 'PRIVACY', 'PARENTAL', 'TANYA_ALAM'));

-- ── Species library ─────────────────────────────────────────────────────────
CREATE TABLE nature_species (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    scientific_name    TEXT        NOT NULL,
    rank               TEXT        NOT NULL DEFAULT 'species' CHECK (rank IN ('species', 'genus', 'family')),
    parent_id          UUID        REFERENCES nature_species(id) ON DELETE SET NULL,
    group_code         TEXT        NOT NULL CHECK (group_code IN
                         ('flower','tree','plant','insect','bird','mammal','reptile','amphibian','fish','spider','mushroom','pet','farm','other')),
    gbif_key           BIGINT,
    safety_level       TEXT        NOT NULL DEFAULT 'care' CHECK (safety_level IN ('ok','care','no_touch','poison_eat')),
    never_safe         BOOLEAN     NOT NULL DEFAULT FALSE,
    ar_card_id         UUID        REFERENCES ar_cards(id) ON DELETE SET NULL,
    status             TEXT        NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','in_review','live')),
    current_version_id UUID,
    reviewed_by        UUID        REFERENCES admin_users(id),
    reviewed_at        TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX idx_nature_species_name ON nature_species (lower(scientific_name), rank);
CREATE INDEX idx_nature_species_gbif   ON nature_species (gbif_key) WHERE gbif_key IS NOT NULL;
CREATE INDEX idx_nature_species_status ON nature_species (status);

-- Versions are immutable. Each clip is {"text", "url", "text_hash"}; a clip is
-- stale when its url is set and text_hash no longer matches its text.
CREATE TABLE nature_species_versions (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    species_id    UUID        NOT NULL REFERENCES nature_species(id) ON DELETE CASCADE,
    version       INTEGER     NOT NULL,
    child_name    TEXT        NOT NULL,
    other_names   TEXT[]      NOT NULL DEFAULT '{}',
    name_clip     JSONB       NOT NULL DEFAULT '{}',
    safety_message TEXT       NOT NULL DEFAULT '',
    safety_clip   JSONB       NOT NULL DEFAULT '{}',
    first_aid_note TEXT       NOT NULL DEFAULT '',
    talk_prompt   TEXT        NOT NULL DEFAULT '',
    facts_young   JSONB       NOT NULL DEFAULT '[]',
    facts_older   JSONB       NOT NULL DEFAULT '[]',
    lifecycle     JSONB,
    created_by    UUID        REFERENCES admin_users(id),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (species_id, version)
);
ALTER TABLE nature_species
    ADD CONSTRAINT fk_nature_species_current_version
    FOREIGN KEY (current_version_id) REFERENCES nature_species_versions(id) ON DELETE SET NULL;

CREATE TABLE nature_species_lookalikes (
    species_id   UUID NOT NULL REFERENCES nature_species(id) ON DELETE CASCADE,
    lookalike_id UUID NOT NULL REFERENCES nature_species(id) ON DELETE CASCADE,
    PRIMARY KEY (species_id, lookalike_id),
    CHECK (species_id <> lookalike_id)
);

-- One answer per group when the library has no live species.
CREATE TABLE nature_group_templates (
    group_code     TEXT PRIMARY KEY CHECK (group_code IN
                     ('flower','tree','plant','insect','bird','mammal','reptile','amphibian','fish','spider','mushroom','pet','farm','other')),
    child_name     TEXT        NOT NULL,
    safety_level   TEXT        NOT NULL CHECK (safety_level IN ('ok','care','no_touch','poison_eat')),
    never_safe     BOOLEAN     NOT NULL DEFAULT FALSE,
    safety_message TEXT        NOT NULL,
    safety_clip    JSONB       NOT NULL DEFAULT '{}',
    facts          JSONB       NOT NULL DEFAULT '[]',
    updated_by     UUID        REFERENCES admin_users(id),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO nature_group_templates (group_code, child_name, safety_level, never_safe, safety_message, facts) VALUES
    ('flower',   'Bunga',          'care',       FALSE, 'Lihat dan cium saja ya. Jangan dimakan.', '[]'),
    ('tree',     'Pohon',          'ok',         FALSE, 'Pohon asyik dilihat. Cuci tangan setelah menyentuh ya.', '[]'),
    ('plant',    'Tumbuhan',       'care',       FALSE, 'Lihat saja ya. Jangan dimakan sebelum Ayah atau Ibu bilang boleh.', '[]'),
    ('insect',   'Serangga',       'care',       FALSE, 'Lihat dari jauh ya. Jangan dipegang.', '[]'),
    ('bird',     'Burung',         'care',       FALSE, 'Lihat dari jauh ya. Jangan dikejar.', '[]'),
    ('mammal',   'Hewan',          'no_touch',   FALSE, 'Lihat dari jauh ya. Jangan dipegang.', '[]'),
    ('reptile',  'Ular atau reptil','no_touch',  TRUE,  'Jangan dekat. Jangan dipegang. Panggil Ayah atau Ibu.', '[]'),
    ('amphibian','Katak',          'care',       FALSE, 'Lihat saja ya. Cuci tangan kalau sudah menyentuh.', '[]'),
    ('fish',     'Ikan',           'ok',         FALSE, 'Lihat dari tepi ya. Jangan masuk air sendiri.', '[]'),
    ('spider',   'Laba-laba',      'no_touch',   TRUE,  'Jangan dipegang. Panggil Ayah atau Ibu.', '[]'),
    ('mushroom', 'Jamur',          'poison_eat', TRUE,  'Jangan dipegang dan jangan dimakan. Panggil Ayah atau Ibu.', '[]'),
    ('pet',      'Hewan peliharaan','care',      FALSE, 'Tanya pemiliknya dulu ya sebelum menyentuh.', '[]'),
    ('farm',     'Hewan ternak',   'care',       FALSE, 'Lihat dari jauh. Jangan dekat sendirian.', '[]'),
    ('other',    'Makhluk alam',   'care',       FALSE, 'Lihat saja ya. Jangan dipegang.', '[]');

-- ── Settings, calibration, counters ─────────────────────────────────────────
CREATE TABLE nature_settings (
    key        TEXT PRIMARY KEY,
    value      JSONB       NOT NULL,
    updated_by UUID        REFERENCES admin_users(id),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO nature_settings (key, value) VALUES
    ('enabled',        'true'),
    ('routes',         '{"plant":{"primary":"plantnet","fallback":"bioclip"},"insect":{"primary":"bioclip"},"animal":{"primary":"bioclip"},"unknown":{"primary":"bioclip"}}'),
    ('thresholds',     '{"default":{"t_high":0.7,"t_low":0.4,"lead":0.2,"safety_candidate":0.15}}'),
    ('daily_limit',    '30'),
    ('device_cap',     '60'),
    ('plantnet_plan',  '"free"'),
    ('plantnet_guard', '450'),
    ('level_thresholds','[1,10,20,30,50]'),
    ('require_server_face_check', 'false'),
    ('prices',         '{"plantnet":0,"bioclip":0}'),
    ('cost_alert_eur', '5');

CREATE TABLE provider_calibrations (
    provider   TEXT        NOT NULL,
    group_code TEXT        NOT NULL DEFAULT '*',
    curve      JSONB       NOT NULL,
    fitted_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (provider, group_code)
);

CREATE TABLE nature_template_counts (
    provider     TEXT        NOT NULL,
    taxon_key    TEXT        NOT NULL,
    taxon_name   TEXT        NOT NULL DEFAULT '',
    group_code   TEXT        NOT NULL,
    never_safe   BOOLEAN     NOT NULL DEFAULT FALSE,
    count        INTEGER     NOT NULL DEFAULT 0,
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (provider, taxon_key)
);
CREATE INDEX idx_nature_template_counts_queue ON nature_template_counts (never_safe DESC, count DESC);

-- ── Identification log and quota ────────────────────────────────────────────
CREATE TABLE nature_identifications (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    child_id      UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    user_id       UUID        NOT NULL REFERENCES parents(id),
    group_hint    TEXT        NOT NULL DEFAULT '',
    route_group   TEXT        NOT NULL DEFAULT 'unknown',
    provider      TEXT        NOT NULL DEFAULT '',
    fallback_used BOOLEAN     NOT NULL DEFAULT FALSE,
    candidates    JSONB       NOT NULL DEFAULT '[]',
    band          TEXT        NOT NULL CHECK (band IN ('high','medium','low','refused')),
    safety_level  TEXT        NOT NULL DEFAULT 'care',
    species_id    UUID        REFERENCES nature_species(id) ON DELETE SET NULL,
    child_pick_id UUID        REFERENCES nature_species(id) ON DELETE SET NULL,
    child_picked_none BOOLEAN NOT NULL DEFAULT FALSE,
    content_source TEXT       NOT NULL DEFAULT 'template' CHECK (content_source IN ('curated','template')),
    photo_key     TEXT,
    latency_ms    INTEGER     NOT NULL DEFAULT 0,
    cost_eur      NUMERIC(10,5) NOT NULL DEFAULT 0,
    wrong_flag    BOOLEAN     NOT NULL DEFAULT FALSE,
    error         TEXT        NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_nature_identifications_child ON nature_identifications (child_id, created_at DESC);
CREATE INDEX idx_nature_identifications_day   ON nature_identifications (created_at);
CREATE INDEX idx_nature_identifications_photo ON nature_identifications (created_at) WHERE photo_key IS NOT NULL;

CREATE TABLE nature_quota (
    child_id UUID    NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    day      DATE    NOT NULL,
    used     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (child_id, day)
);

CREATE TABLE nature_capture_refusals (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    child_id   UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    reason     TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- ── Journal, missions, Kartu Koleksi finds ──────────────────────────────────
CREATE TABLE nature_journal_entries (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    child_id       UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    species_id     UUID        NOT NULL REFERENCES nature_species(id) ON DELETE CASCADE,
    place_label    TEXT        NOT NULL DEFAULT '',
    photo_key      TEXT,
    times_found    INTEGER     NOT NULL DEFAULT 1,
    first_found_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_found_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at     TIMESTAMPTZ,
    UNIQUE (child_id, species_id)
);

-- Replays of a save with the same client_id return the stored response.
CREATE TABLE nature_journal_saves (
    client_id  UUID PRIMARY KEY,
    child_id   UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    response   JSONB       NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE nature_missions (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code        TEXT        NOT NULL UNIQUE,
    title       TEXT        NOT NULL,
    rule        JSONB       NOT NULL,
    sticker_code TEXT       NOT NULL DEFAULT '',
    active      BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE child_nature_missions (
    child_id     UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    mission_id   UUID        NOT NULL REFERENCES nature_missions(id) ON DELETE CASCADE,
    week_start   DATE        NOT NULL,
    progress     INTEGER     NOT NULL DEFAULT 0,
    completed_at TIMESTAMPTZ,
    claimed_at   TIMESTAMPTZ,
    PRIMARY KEY (child_id, mission_id, week_start)
);

INSERT INTO nature_missions (code, title, rule, sticker_code) VALUES
    ('find_3_plants',  'Temukan 3 tumbuhan',   '{"group":"plant","count":3}',   'sticker_plant'),
    ('find_2_insects', 'Temukan 2 serangga',   '{"group":"insect","count":2}',  'sticker_insect'),
    ('find_1_bird',    'Temukan 1 burung',     '{"group":"bird","count":1}',    'sticker_bird'),
    ('find_2_flowers', 'Temukan 2 bunga',      '{"group":"flower","count":2}',  'sticker_flower'),
    ('find_5_any',     'Temukan 5 makhluk apa saja', '{"count":5}',            'sticker_any');

CREATE TABLE child_card_finds (
    child_id   UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    ar_card_id UUID        NOT NULL REFERENCES ar_cards(id) ON DELETE CASCADE,
    found_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (child_id, ar_card_id)
);

-- Off until the app ships and the plan's launch gates are met.
INSERT INTO app_feature_flags (key, name, description, is_enabled) VALUES
    ('tanya_alam', 'Tanya Alam', 'Foto alam dan jurnal (bagian dari Akses Premium).', FALSE)
ON CONFLICT (key) DO NOTHING;
