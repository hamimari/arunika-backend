-- V78: Momen Tumbuh — encrypted moment/letter records, device keys, letter time
-- locks, Drive link, per-child settings, backoffice content, usage counters and
-- the reminder log. No photo, video, voice, title or note is stored in plain form.

CREATE SEQUENCE IF NOT EXISTS momen_change_seq;

CREATE TABLE IF NOT EXISTS momen_devices (
    id                  UUID PRIMARY KEY,
    user_id             UUID        NOT NULL REFERENCES parents(id) ON DELETE CASCADE,
    author_label        TEXT        NOT NULL CHECK (author_label IN ('bunda', 'ayah')),
    device_kind         TEXT        NOT NULL CHECK (device_kind IN ('phone', 'tablet')),
    public_key          BYTEA       NOT NULL CHECK (octet_length(public_key) = 32),
    status              TEXT        NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'trusted', 'revoked')),
    drive_account_ct    BYTEA,
    drive_state         TEXT        NOT NULL DEFAULT 'none' CHECK (drive_state IN ('none', 'connected', 'error')),
    pending_uploads     INTEGER     NOT NULL DEFAULT 0 CHECK (pending_uploads >= 0),
    last_sync_at        TIMESTAMPTZ,
    last_error          TEXT        CHECK (last_error IN ('network', 'server', 'decrypt', 'drive_auth', 'drive_quota', 'drive_folder_missing', 'drive_network')),
    sync_failures       INTEGER     NOT NULL DEFAULT 0,
    resync_requested_at TIMESTAMPTZ,
    last_seen_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS momen_devices_user_idx ON momen_devices (user_id);

CREATE TABLE IF NOT EXISTS momen_family_keys (
    user_id     UUID        NOT NULL REFERENCES parents(id) ON DELETE CASCADE,
    key_version INTEGER     NOT NULL CHECK (key_version >= 1),
    device_id   UUID        NOT NULL REFERENCES momen_devices(id) ON DELETE CASCADE,
    wrapped_key BYTEA       NOT NULL CHECK (octet_length(wrapped_key) = 105),
    wrapped_by  UUID        REFERENCES momen_devices(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, key_version, device_id)
);

CREATE TABLE IF NOT EXISTS momen_recovery_keys (
    user_id     UUID        NOT NULL REFERENCES parents(id) ON DELETE CASCADE,
    key_version INTEGER     NOT NULL,
    wrapped_key BYTEA       NOT NULL CHECK (octet_length(wrapped_key) BETWEEN 40 AND 200),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, key_version)
);

CREATE TABLE IF NOT EXISTS momen_records (
    id                UUID PRIMARY KEY,
    user_id           UUID        NOT NULL REFERENCES parents(id) ON DELETE CASCADE,
    child_id          UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    kind              TEXT        NOT NULL CHECK (kind IN ('moment', 'letter')),
    tag               TEXT        CHECK (tag IN ('milestone', 'bebas', 'mpasi', 'tradisi', 'bulanan', 'ukur')),
    source            TEXT        NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'gallery', 'monthly', 'measurement', 'milestone', 'mpasi', 'tradisi', 'letter')),
    moment_date       DATE        NOT NULL,
    ciphertext        BYTEA       NOT NULL CHECK (octet_length(ciphertext) <= 65536),
    nonce             BYTEA       NOT NULL CHECK (octet_length(nonce) IN (0, 24)),
    key_version       INTEGER     NOT NULL,
    version           INTEGER     NOT NULL DEFAULT 1,
    change_seq        BIGINT      NOT NULL DEFAULT nextval('momen_change_seq'),
    updated_by_device UUID,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at        TIMESTAMPTZ,
    CHECK ((kind = 'letter') = (tag IS NULL))
);
CREATE INDEX IF NOT EXISTS momen_records_user_seq_idx ON momen_records (user_id, change_seq);
CREATE INDEX IF NOT EXISTS momen_records_child_idx ON momen_records (child_id, updated_at) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS momen_records_deleted_idx ON momen_records (deleted_at) WHERE deleted_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS momen_letter_locks (
    record_id    UUID PRIMARY KEY REFERENCES momen_records(id) ON DELETE CASCADE,
    user_id      UUID        NOT NULL REFERENCES parents(id) ON DELETE CASCADE,
    writer_label TEXT        NOT NULL CHECK (writer_label IN ('bunda', 'ayah')),
    open_on      DATE        NOT NULL,
    wrapped_key  BYTEA       NOT NULL CHECK (octet_length(wrapped_key) BETWEEN 40 AND 200),
    key_version  INTEGER     NOT NULL,
    released_at  TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS momen_letter_locks_open_idx ON momen_letter_locks (open_on) WHERE released_at IS NULL;

CREATE TABLE IF NOT EXISTS momen_drive_links (
    user_id         UUID PRIMARY KEY REFERENCES parents(id) ON DELETE CASCADE,
    owner_device_id UUID        REFERENCES momen_devices(id) ON DELETE SET NULL,
    folder_id       TEXT        NOT NULL CHECK (char_length(folder_id) BETWEEN 10 AND 200),
    shared_with     JSONB       NOT NULL DEFAULT '[]',
    status          TEXT        NOT NULL DEFAULT 'connected' CHECK (status IN ('connected', 'revoked', 'error')),
    last_backup_at  TIMESTAMPTZ,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS momen_child_settings (
    child_id        UUID PRIMARY KEY REFERENCES children(id) ON DELETE CASCADE,
    user_id         UUID        NOT NULL REFERENCES parents(id) ON DELETE CASCADE,
    reminders_on    BOOLEAN     NOT NULL DEFAULT TRUE,
    public_check_on BOOLEAN     NOT NULL DEFAULT TRUE,
    hidden_events   TEXT[]      NOT NULL DEFAULT '{}',
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS momen_content (
    id           BIGSERIAL PRIMARY KEY,
    type         TEXT        NOT NULL CHECK (type IN ('idea', 'event', 'reminder', 'theme', 'map_theme')),
    payload      JSONB       NOT NULL,
    status       TEXT        NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'live', 'inactive')),
    sort         INTEGER     NOT NULL DEFAULT 0,
    updated_by   UUID        REFERENCES admin_users(id),
    published_by UUID        REFERENCES admin_users(id),
    published_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS momen_content_type_idx ON momen_content (type, status, sort);

CREATE TABLE IF NOT EXISTS momen_events (
    id      BIGSERIAL PRIMARY KEY,
    user_id UUID        NOT NULL REFERENCES parents(id) ON DELETE CASCADE,
    event   TEXT        NOT NULL,
    props   JSONB       NOT NULL DEFAULT '{}',
    at      TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS momen_events_at_idx ON momen_events (event, at);

CREATE TABLE IF NOT EXISTS momen_reminder_log (
    child_id        UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    user_id         UUID        NOT NULL REFERENCES parents(id) ON DELETE CASCADE,
    trigger         TEXT        NOT NULL CHECK (trigger IN ('monthly', 'birthday', 'letter_open', 'inactive')),
    period_key      TEXT        NOT NULL,
    status          TEXT        NOT NULL CHECK (status IN ('pending', 'sent', 'failed')),
    notification_id UUID,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (child_id, trigger, period_key)
);

CREATE TABLE IF NOT EXISTS momen_purge_state (
    id        SMALLINT PRIMARY KEY CHECK (id = 1),
    watermark BIGINT NOT NULL DEFAULT 0
);
INSERT INTO momen_purge_state (id, watermark) VALUES (1, 0) ON CONFLICT (id) DO NOTHING;

INSERT INTO app_feature_flags (key, name, description, is_enabled) VALUES
    ('momen_enabled', 'Momen Tumbuh', 'Tumbuh › Momen: timeline, share cards, letters, Drive backup and Momen reminders.', FALSE)
ON CONFLICT (key) DO NOTHING;

-- Seed content from the design; the content team reviews it before the flag goes on.
INSERT INTO momen_content (type, payload, status, sort)
SELECT v.type, v.payload, v.status, v.sort FROM (VALUES
    ('idea', '{"min_months": 0, "max_months": 1, "text": "Foto pertama di rumah", "milestone_label": null, "tag": "bebas"}'::jsonb, 'live', 10),
    ('idea', '{"min_months": 2, "max_months": 3, "text": "Senyum sosial pertama", "milestone_label": "Tersenyum saat diajak bicara", "tag": "milestone"}'::jsonb, 'live', 20),
    ('idea', '{"min_months": 4, "max_months": 6, "text": "Tengkurap pertama", "milestone_label": "Tengkurap sendiri", "tag": "milestone"}'::jsonb, 'live', 30),
    ('idea', '{"min_months": 4, "max_months": 6, "text": "Ketawa keras pertama", "milestone_label": "Tertawa keras", "tag": "milestone"}'::jsonb, 'live', 40),
    ('idea', '{"min_months": 6, "max_months": 6, "text": "Suapan MPASI pertama", "milestone_label": null, "tag": "mpasi"}'::jsonb, 'live', 50),
    ('idea', '{"min_months": 6, "max_months": 9, "text": "Gigi pertama tumbuh", "milestone_label": null, "tag": "bebas"}'::jsonb, 'live', 60),
    ('idea', '{"min_months": 9, "max_months": 12, "text": "Langkah pertama", "milestone_label": "Berjalan dengan bantuan", "tag": "milestone"}'::jsonb, 'live', 70),
    ('idea', '{"min_months": 12, "max_months": 18, "text": "Kata pertama", "milestone_label": "Mengucap 1–3 kata", "tag": "milestone"}'::jsonb, 'live', 80),
    ('event', '{"key": "aqiqah", "name": "Aqiqah", "when_label": "hari ke-7", "note": "Umumnya keluarga muslim", "illustration_asset_id": null, "month": 0}'::jsonb, 'live', 90),
    ('event', '{"key": "selapanan", "name": "Selapanan", "when_label": "hari ke-35", "note": "Tradisi Jawa", "illustration_asset_id": null, "month": 1}'::jsonb, 'live', 100),
    ('event', '{"key": "cukur_rambut", "name": "Cukur rambut", "when_label": "bulan pertama", "note": "Banyak keluarga", "illustration_asset_id": null, "month": 0}'::jsonb, 'live', 110),
    ('event', '{"key": "telonan", "name": "Nyelangkatan / Telonan", "when_label": "3 bln", "note": "Bali / Jawa", "illustration_asset_id": null, "month": 3}'::jsonb, 'live', 120),
    ('event', '{"key": "tedhak_siten", "name": "Tedhak siten", "when_label": "sekitar 7–8 bulan", "note": "Tradisi Jawa, turun tanah", "illustration_asset_id": null, "month": 7}'::jsonb, 'live', 130),
    ('event', '{"key": "ultah_1", "name": "Ulang tahun ke-1", "when_label": "12 bulan", "note": "Semua keluarga", "illustration_asset_id": null, "month": 12}'::jsonb, 'live', 140),
    ('event', '{"key": "baptis", "name": "Baptis", "when_label": "—", "note": "Keluarga kristiani", "illustration_asset_id": null}'::jsonb, 'draft', 150),
    ('event', '{"key": "lain", "name": "Acara lain", "when_label": "tulis sendiri", "note": "Ditulis sendiri oleh orang tua", "illustration_asset_id": null}'::jsonb, 'live', 160),
    ('reminder', '{"trigger": "monthly", "text": "{nama} genap {n} bulan hari ini!", "min_months": 1, "max_months": 24, "cap_days": 28, "send_hour": 9}'::jsonb, 'live', 170),
    ('reminder', '{"trigger": "birthday", "text": "Selamat ulang tahun ke-{n}, {nama}!", "min_months": 24, "max_months": 96, "cap_days": 360, "send_hour": 9}'::jsonb, 'live', 180),
    ('reminder', '{"trigger": "letter_open", "text": "Surat untuk {nama} siap dibuka", "min_months": 0, "max_months": 240, "cap_days": 0, "send_hour": 9}'::jsonb, 'live', 190),
    ('reminder', '{"trigger": "inactive", "text": "Ada cerita baru dari {nama} minggu ini?", "min_months": 0, "max_months": 36, "cap_days": 21, "send_hour": 9}'::jsonb, 'live', 200),
    ('theme', '{"key": "krem", "name": "Krem", "bg": "#FFF8F1", "ink": "#231F1C", "accent": "#C8581A", "sticker_set": "angka", "tier": "free"}'::jsonb, 'live', 210),
    ('theme', '{"key": "langit", "name": "Langit", "bg": "#E3EEFA", "ink": "#1F3550", "accent": "#33506E", "sticker_set": "angka", "tier": "free"}'::jsonb, 'live', 220),
    ('theme', '{"key": "malam", "name": "Malam", "bg": "#2B2440", "ink": "#FFFFFF", "accent": "#E39A5B", "sticker_set": "bulan_bintang", "tier": "premium"}'::jsonb, 'live', 230),
    ('theme', '{"key": "kebun", "name": "Kebun", "bg": "#E6F2D8", "ink": "#24461A", "accent": "#3F7A1F", "sticker_set": "daun", "tier": "premium"}'::jsonb, 'live', 240),
    ('theme', '{"key": "tradisi", "name": "Tradisi", "bg": "#FFF3D1", "ink": "#231F1C", "accent": "#8A6400", "sticker_set": "acara", "tier": "free"}'::jsonb, 'live', 250),
    ('theme', '{"key": "ulang_tahun", "name": "Ulang tahun", "bg": "#F3E7FA", "ink": "#231F1C", "accent": "#6A3F8A", "sticker_set": "kue", "tier": "free"}'::jsonb, 'live', 260),
    ('map_theme', '{"year": 1, "name": "Kebun", "landmark_label": "Ulang tahun ke-1", "sky": "#CFEAF7", "path": "#F6E6C8", "path_edge": "#E9D3AE", "path_done": "#F0C089", "ink": "#3F7A1F", "chip": "#FFFFFF", "label_y": 262, "scenery_url": "https://media.haloarunika.com/momen/map/year-1/scenery.svg", "cloud_url": "https://media.haloarunika.com/momen/map/year-1/cloud.svg", "butterfly_url": "https://media.haloarunika.com/momen/map/year-1/butterfly.svg", "balloons_url": "https://media.haloarunika.com/momen/map/year-1/balloons.svg", "landmark_url": "https://media.haloarunika.com/momen/map/year-1/landmark.svg"}'::jsonb, 'live', 300),
    ('map_theme', '{"year": 2, "name": "Pantai", "landmark_label": "Ulang tahun ke-2", "sky": "#CDEBF7", "path": "#F6E6C8", "path_edge": "#E3C79A", "path_done": "#F0C089", "ink": "#9A6B18", "chip": "#FFFFFF", "label_y": 238, "scenery_url": "https://media.haloarunika.com/momen/map/year-2/scenery.svg", "cloud_url": "https://media.haloarunika.com/momen/map/year-2/cloud.svg", "butterfly_url": "https://media.haloarunika.com/momen/map/year-2/butterfly.svg", "balloons_url": "https://media.haloarunika.com/momen/map/year-2/balloons.svg", "landmark_url": "https://media.haloarunika.com/momen/map/year-2/landmark.svg"}'::jsonb, 'live', 310),
    ('map_theme', '{"year": 3, "name": "Hutan", "landmark_label": "Ulang tahun ke-3", "sky": "#BFE2EC", "path": "#E7D2AE", "path_edge": "#C9A87C", "path_done": "#E7B57B", "ink": "#2F6440", "chip": "#FFFFFF", "label_y": 236, "scenery_url": "https://media.haloarunika.com/momen/map/year-3/scenery.svg", "cloud_url": "https://media.haloarunika.com/momen/map/year-3/cloud.svg", "butterfly_url": "https://media.haloarunika.com/momen/map/year-3/butterfly.svg", "balloons_url": "https://media.haloarunika.com/momen/map/year-3/balloons.svg", "landmark_url": "https://media.haloarunika.com/momen/map/year-3/landmark.svg"}'::jsonb, 'live', 320),
    ('map_theme', '{"year": 4, "name": "Sawah", "landmark_label": "Ulang tahun ke-4", "sky": "#CFEAF7", "path": "#F2E2BE", "path_edge": "#D8B98A", "path_done": "#EEBE84", "ink": "#5C7A1C", "chip": "#FFFFFF", "label_y": 234, "scenery_url": "https://media.haloarunika.com/momen/map/year-4/scenery.svg", "cloud_url": "https://media.haloarunika.com/momen/map/year-4/cloud.svg", "butterfly_url": "https://media.haloarunika.com/momen/map/year-4/butterfly.svg", "balloons_url": "https://media.haloarunika.com/momen/map/year-4/balloons.svg", "landmark_url": "https://media.haloarunika.com/momen/map/year-4/landmark.svg"}'::jsonb, 'live', 330),
    ('map_theme', '{"year": 5, "name": "Gunung", "landmark_label": "Ulang tahun ke-5", "sky": "#CBE4F4", "path": "#DCD3C4", "path_edge": "#B9AFA2", "path_done": "#E1B687", "ink": "#4A5A6B", "chip": "#FFFFFF", "label_y": 250, "scenery_url": "https://media.haloarunika.com/momen/map/year-5/scenery.svg", "cloud_url": "https://media.haloarunika.com/momen/map/year-5/cloud.svg", "butterfly_url": "https://media.haloarunika.com/momen/map/year-5/butterfly.svg", "balloons_url": "https://media.haloarunika.com/momen/map/year-5/balloons.svg", "landmark_url": "https://media.haloarunika.com/momen/map/year-5/landmark.svg"}'::jsonb, 'live', 340),
    ('map_theme', '{"year": 6, "name": "Kota kecil", "landmark_label": "Ulang tahun ke-6", "sky": "#D4E9F6", "path": "#DED8CE", "path_edge": "#B8B2A8", "path_done": "#E2B88C", "ink": "#8A4A10", "chip": "#FFFFFF", "label_y": 228, "scenery_url": "https://media.haloarunika.com/momen/map/year-6/scenery.svg", "cloud_url": "https://media.haloarunika.com/momen/map/year-6/cloud.svg", "butterfly_url": "https://media.haloarunika.com/momen/map/year-6/butterfly.svg", "balloons_url": "https://media.haloarunika.com/momen/map/year-6/balloons.svg", "landmark_url": "https://media.haloarunika.com/momen/map/year-6/landmark.svg"}'::jsonb, 'live', 350),
    ('map_theme', '{"year": 7, "name": "Laut", "landmark_label": "Ulang tahun ke-7", "sky": "#BFE4F2", "path": "#F4E3BE", "path_edge": "#D8B98A", "path_done": "#EFBF84", "ink": "#2E6480", "chip": "#FFFFFF", "label_y": 242, "scenery_url": "https://media.haloarunika.com/momen/map/year-7/scenery.svg", "cloud_url": "https://media.haloarunika.com/momen/map/year-7/cloud.svg", "butterfly_url": "https://media.haloarunika.com/momen/map/year-7/butterfly.svg", "balloons_url": "https://media.haloarunika.com/momen/map/year-7/balloons.svg", "landmark_url": "https://media.haloarunika.com/momen/map/year-7/landmark.svg"}'::jsonb, 'live', 360),
    ('map_theme', '{"year": 8, "name": "Langit malam", "landmark_label": "Ulang tahun ke-8", "sky": "#1C2748", "path": "#6C7CA8", "path_edge": "#4A5A86", "path_done": "#BEA872", "ink": "#2C3A63", "chip": "#FFF3C9", "label_y": 218, "scenery_url": "https://media.haloarunika.com/momen/map/year-8/scenery.svg", "cloud_url": "https://media.haloarunika.com/momen/map/year-8/cloud.svg", "butterfly_url": "https://media.haloarunika.com/momen/map/year-8/butterfly.svg", "balloons_url": "https://media.haloarunika.com/momen/map/year-8/balloons.svg", "landmark_url": "https://media.haloarunika.com/momen/map/year-8/landmark.svg"}'::jsonb, 'live', 370)
) AS v(type, payload, status, sort)
WHERE NOT EXISTS (SELECT 1 FROM momen_content);
