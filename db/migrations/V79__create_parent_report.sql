-- V77: Laporan Orang Tua (Tumbuh › Belajar) — app play sessions, PAUD-reviewed
-- weekly tips, the weekly summary opt-out and send log, and the report_v1 flag.
-- No photos, words, places or names are stored here.

CREATE TABLE IF NOT EXISTS play_events (
    id          UUID PRIMARY KEY,
    child_id    UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    device_id   UUID        NOT NULL,
    device_kind TEXT        NOT NULL CHECK (device_kind IN ('phone', 'tablet')),
    feature     TEXT        NOT NULL CHECK (feature IN ('huruf', 'berburu_huruf', 'angka', 'dongeng', 'kartu_ar')),
    kind        TEXT        NOT NULL DEFAULT 'session' CHECK (kind IN ('session')),
    started_at  TIMESTAMPTZ NOT NULL,
    duration_s  INTEGER     NOT NULL CHECK (duration_s BETWEEN 1 AND 3600),
    local_day   DATE        NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS play_events_child_day_idx ON play_events (child_id, local_day);
CREATE INDEX IF NOT EXISTS play_events_received_idx ON play_events (received_at);

CREATE TABLE IF NOT EXISTS report_tips (
    id          BIGSERIAL   PRIMARY KEY,
    feature     TEXT        NOT NULL CHECK (feature IN ('huruf', 'angka', 'umum')),
    rule_kind   TEXT        NOT NULL CHECK (rule_kind IN ('huruf_confusion', 'huruf_next_letter', 'angka_age', 'umum')),
    letters     TEXT[]      NOT NULL DEFAULT '{}',
    age         SMALLINT    CHECK (age BETWEEN 3 AND 6),
    text        TEXT        NOT NULL CHECK (char_length(text) BETWEEN 10 AND 280),
    min_age     SMALLINT    CHECK (min_age BETWEEN 2 AND 8),
    max_age     SMALLINT    CHECK (max_age BETWEEN 2 AND 8),
    status      TEXT        NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'review', 'live')),
    reviewed_by UUID        REFERENCES admin_users(id),
    reviewed_at TIMESTAMPTZ,
    updated_by  UUID        REFERENCES admin_users(id),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (min_age IS NULL OR max_age IS NULL OR min_age <= max_age)
);
CREATE INDEX IF NOT EXISTS report_tips_live_idx ON report_tips (feature, rule_kind) WHERE status = 'live';

CREATE TABLE IF NOT EXISTS notification_preferences (
    user_id                   UUID        PRIMARY KEY REFERENCES parents(id) ON DELETE CASCADE,
    weekly_summary            BOOLEAN     NOT NULL DEFAULT TRUE,
    weekly_summary_changed_at TIMESTAMPTZ,
    updated_at                TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS report_summary_log (
    user_id         UUID        NOT NULL REFERENCES parents(id) ON DELETE CASCADE,
    week_start      DATE        NOT NULL,
    status          TEXT        NOT NULL CHECK (status IN ('pending', 'sent', 'skipped_off', 'skipped_empty', 'failed')),
    children_count  SMALLINT    NOT NULL DEFAULT 0,
    notification_id UUID,
    delivered       SMALLINT    NOT NULL DEFAULT 0,
    failed          SMALLINT    NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    sent_at         TIMESTAMPTZ,
    PRIMARY KEY (user_id, week_start)
);
CREATE INDEX IF NOT EXISTS report_summary_log_week_idx ON report_summary_log (week_start, status);

INSERT INTO app_feature_flags (key, name, description, is_enabled) VALUES
    ('report_v1', 'Laporan Orang Tua', 'Tumbuh › Belajar, Beranda "Minggu ini", play-time tracking and the Sunday summary.', FALSE)
ON CONFLICT (key) DO NOTHING;

-- Seed tips: the copy the app ships today, so the report is never empty.
INSERT INTO report_tips (feature, rule_kind, text, status)
SELECT v.feature, v.rule_kind, v.text, 'live'
FROM (VALUES
    ('huruf', 'huruf_confusion', '{nama} sering tertukar {huruf_kecil} dan {tertukar_kecil}. Minggu depan, ajak ia berburu benda berawalan {tertukar} ({contoh}) lalu benda berawalan {huruf}.'),
    ('huruf', 'huruf_next_letter', 'Minggu depan, ajak {nama} berburu benda berawalan {huruf}, misalnya {contoh}.'),
    ('angka', 'angka_age', 'Saat makan, ajak {nama} menghitung {jumlah} sendok sambil menyentuhnya satu per satu.'),
    ('umum', 'umum', 'Ajak {nama} bercerita tentang permainan favoritnya minggu ini.')
) AS v (feature, rule_kind, text)
WHERE NOT EXISTS (SELECT 1 FROM report_tips);
