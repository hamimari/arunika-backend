-- V70: the abandoned generic `categories` table becomes the Belajar menu —
-- one fixed row per Belajar hub card, holding the card's name, subtitle
-- (description) and icon image.
-- Turning a card on or off is done with feature flags, not here.

ALTER TABLE categories ADD COLUMN IF NOT EXISTS key VARCHAR(32);
ALTER TABLE categories ADD COLUMN IF NOT EXISTS description TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS categories_key_unique ON categories (key);

-- Nothing references categories except the legacy dongengs.category_id
-- (no foreign key; the app filters by dongeng_category_id instead).
UPDATE dongengs SET category_id = NULL WHERE category_id IS NOT NULL;
DELETE FROM categories WHERE key IS NULL;

INSERT INTO categories (id, key, name, description, image_url, hidden, created_at, updated_at, is_deleted) VALUES
    ('b1e1a000-0000-4000-8000-000000000001', 'kartu_ar', 'Kartu AR', 'Lihat hewan jadi nyata lewat kamera', '', FALSE, now(), now(), FALSE),
    ('b1e1a000-0000-4000-8000-000000000002', 'dongeng',  'Dongeng',  'Cerita seru penuh pesan baik', '', FALSE, now(), now(), FALSE),
    ('b1e1a000-0000-4000-8000-000000000003', 'angka',    'Angka',    'Kenal angka, hitung benda, jawab soal', '', FALSE, now(), now(), FALSE),
    ('b1e1a000-0000-4000-8000-000000000004', 'huruf',    'Huruf',    'Kenal huruf A sampai Z', '', FALSE, now(), now(), FALSE)
ON CONFLICT DO NOTHING;

-- On/off switches for the two cards that had none. Enabled: both cards exist today.
INSERT INTO app_feature_flags (key, name, description, is_enabled) VALUES
    ('belajar_kartu_ar', 'Belajar Kartu AR', 'Kartu AR card on Belajar.', TRUE),
    ('belajar_dongeng',  'Belajar Dongeng',  'Dongeng card on Belajar.',  TRUE)
ON CONFLICT (key) DO NOTHING;
