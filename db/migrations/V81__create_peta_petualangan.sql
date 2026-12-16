-- V79: Peta Petualangan — map documents, hunts and clues, plays, playdate shares,
-- component library and packs, riddles, templates, hunt ideas, moderation holds,
-- per-feature admin roles. Maps never hold photos, GPS or addresses.

DO $$ BEGIN
    CREATE TYPE pp_clue_kind AS ENUM ('riddle', 'kartu', 'alam');  -- kartu, alam: phase 2, rejected by the API in phase 1
EXCEPTION WHEN duplicate_object THEN NULL; END $$;

CREATE TABLE IF NOT EXISTS admin_feature_roles (
    admin_id   UUID        NOT NULL REFERENCES admin_users(id) ON DELETE CASCADE,
    role       TEXT        NOT NULL CHECK (role IN ('pp_content', 'pp_moderator')),
    granted_by UUID        REFERENCES admin_users(id) ON DELETE SET NULL,
    granted_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (admin_id, role)
);

-- ── Library ──────────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS pp_components (
    id          TEXT PRIMARY KEY CHECK (id ~ '^[a-z][a-z0-9_]{1,31}$'),
    name        TEXT        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 40),
    grp         TEXT        NOT NULL CHECK (grp IN ('hiasan','alam','bangunan','bermain','jalur','perabot','mainan','ruang','penanda')),
    app_tab     TEXT        NOT NULL CHECK (app_tab IN ('stiker','gambar','jalur','penanda','perabot','mainan','ruangan')),
    layer       TEXT        NOT NULL CHECK (layer IN ('dalam','luar','keduanya')),
    w           SMALLINT    NOT NULL CHECK (w BETWEEN 1 AND 4),
    h           SMALLINT    NOT NULL CHECK (h BETWEEN 1 AND 4),
    is_path     BOOLEAN     NOT NULL DEFAULT FALSE,
    unsafe      BOOLEAN     NOT NULL DEFAULT FALSE,
    blocking    BOOLEAN     NOT NULL DEFAULT FALSE,
    rotatable   BOOLEAN     NOT NULL DEFAULT FALSE,
    connects    BOOLEAN     NOT NULL DEFAULT FALSE,
    links_layer BOOLEAN     NOT NULL DEFAULT FALSE,   -- house/school: tap opens the inside layer
    visible     BOOLEAN     NOT NULL DEFAULT TRUE,
    sort        SMALLINT    NOT NULL DEFAULT 0,
    svg_key     TEXT,                                  -- public store key pp/svg/{sha256}.svg
    svg_sha256  TEXT        CHECK (svg_sha256 ~ '^[0-9a-f]{64}$'),
    svg_bytes   INTEGER     CHECK (svg_bytes BETWEEN 1 AND 40960),
    updated_by  UUID        REFERENCES admin_users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (NOT (is_path AND (w <> 1 OR h <> 1)))
);

CREATE TABLE IF NOT EXISTS pp_bases (                  -- base art per layer (halaman_v2, denah_2kamar_v1)
    id          TEXT PRIMARY KEY CHECK (id ~ '^[a-z][a-z0-9_]{1,31}$'),
    name        TEXT        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 40),
    kind        TEXT        NOT NULL CHECK (kind IN ('inside','outside')),
    svg_key     TEXT,
    svg_sha256  TEXT        CHECK (svg_sha256 ~ '^[0-9a-f]{64}$'),
    svg_bytes   INTEGER     CHECK (svg_bytes BETWEEN 1 AND 81920),
    updated_by  UUID        REFERENCES admin_users(id) ON DELETE SET NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS pp_packs (
    version      INTEGER PRIMARY KEY CHECK (version >= 1),
    manifest     JSONB       NOT NULL,
    zip_key      TEXT        NOT NULL,                 -- packs/komponen/v{n}.zip (public store)
    sha256       TEXT        NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size_bytes   INTEGER     NOT NULL CHECK (size_bytes BETWEEN 1 AND 3145728),
    published_by UUID        REFERENCES admin_users(id) ON DELETE SET NULL,
    published_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS pp_templates (
    id          TEXT PRIMARY KEY CHECK (id ~ '^[a-z][a-z0-9_]{1,31}$'),
    name        TEXT        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 40),
    description TEXT        NOT NULL DEFAULT '' CHECK (char_length(description) <= 200),
    layers      TEXT[]      NOT NULL CHECK (layers <@ ARRAY['dalam','luar']::TEXT[] AND cardinality(layers) BETWEEN 1 AND 2),
    doc         JSONB       NOT NULL,                  -- a map document (schema 1) without map_id/rev
    premium     BOOLEAN     NOT NULL DEFAULT FALSE,
    age_min     SMALLINT    CHECK (age_min BETWEEN 2 AND 12),
    age_max     SMALLINT    CHECK (age_max BETWEEN 2 AND 12),
    status      TEXT        NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','live','hidden')),
    sort        SMALLINT    NOT NULL DEFAULT 0,
    updated_by  UUID        REFERENCES admin_users(id) ON DELETE SET NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS pp_riddles (
    id             UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    component_id   TEXT        NOT NULL REFERENCES pp_components(id),
    text           TEXT        NOT NULL CHECK (char_length(text) BETWEEN 5 AND 200),
    age_min        SMALLINT    NOT NULL DEFAULT 3 CHECK (age_min BETWEEN 2 AND 12),
    age_max        SMALLINT    NOT NULL DEFAULT 8 CHECK (age_max BETWEEN 2 AND 12),
    voice_asset_id UUID        REFERENCES content_assets(id) ON DELETE SET NULL,
    status         TEXT        NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','live','hidden')),
    updated_by     UUID        REFERENCES admin_users(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (age_min <= age_max),
    CHECK (status <> 'live' OR voice_asset_id IS NOT NULL)        -- R6.6
);
CREATE INDEX IF NOT EXISTS pp_riddles_component_idx ON pp_riddles (component_id) WHERE status = 'live';

CREATE TABLE IF NOT EXISTS pp_hunt_ideas (
    id         UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    name       TEXT        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 40),
    steps      JSONB       NOT NULL,      -- [{"component_id":"kasur","layer":"dalam"}, …], 2–10 then treasure
    age_min    SMALLINT    NOT NULL DEFAULT 3,
    age_max    SMALLINT    NOT NULL DEFAULT 8,
    premium    BOOLEAN     NOT NULL DEFAULT FALSE,
    status     TEXT        NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','live','hidden')),
    updated_by UUID        REFERENCES admin_users(id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- ── Family data ──────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS pp_maps (
    id           UUID PRIMARY KEY,                    -- client-minted v4
    account_id   UUID        NOT NULL REFERENCES parents(id),
    child_id     UUID        REFERENCES children(id) ON DELETE SET NULL,
    name         TEXT        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 40),
    template     TEXT        NOT NULL,
    layers       TEXT[]      NOT NULL,
    doc          JSONB       NOT NULL,
    rev          INTEGER     NOT NULL DEFAULT 1 CHECK (rev >= 1),
    pack_version INTEGER     NOT NULL DEFAULT 0,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at   TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS pp_maps_account_idx ON pp_maps (account_id) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS pp_hunts (
    id         UUID PRIMARY KEY,                      -- client-minted v4
    map_id     UUID        NOT NULL REFERENCES pp_maps(id) ON DELETE CASCADE,
    account_id UUID        NOT NULL REFERENCES parents(id),
    title      TEXT        NOT NULL CHECK (char_length(title) BETWEEN 1 AND 40),
    created_by TEXT        NOT NULL CHECK (created_by IN ('parent','child')),
    status     TEXT        NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','ready','needs_review','archived')),
    checklist  JSONB       NOT NULL DEFAULT '{"reachable":false,"no_unsafe_places":false,"door_adult":false,"treat_hidden":false}',
    map_rev    INTEGER     NOT NULL,
    rev        INTEGER     NOT NULL DEFAULT 1,
    ready_at   TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS pp_hunts_map_idx ON pp_hunts (map_id);
CREATE INDEX IF NOT EXISTS pp_hunts_account_idx ON pp_hunts (account_id);

CREATE TABLE IF NOT EXISTS pp_clues (
    id               UUID PRIMARY KEY,                -- client-minted v4
    hunt_id          UUID        NOT NULL REFERENCES pp_hunts(id) ON DELETE CASCADE,
    position         SMALLINT    NOT NULL CHECK (position BETWEEN 1 AND 11),
    is_treasure      BOOLEAN     NOT NULL DEFAULT FALSE,
    kind             pp_clue_kind NOT NULL DEFAULT 'riddle',
    layer            TEXT        NOT NULL CHECK (layer IN ('dalam','luar')),
    x                SMALLINT    NOT NULL CHECK (x BETWEEN 0 AND 31),
    y                SMALLINT    NOT NULL CHECK (y BETWEEN 0 AND 31),
    anchor_item      TEXT,                            -- server-computed (D-VAL N1)
    room_id          TEXT,                            -- server-computed (D-VAL N2)
    riddle_id        UUID        REFERENCES pp_riddles(id) ON DELETE SET NULL,
    text             TEXT        CHECK (char_length(text) <= 200),
    voice_key        TEXT,                            -- private store key, server-generated
    voice_ms         INTEGER     CHECK (voice_ms BETWEEN 1 AND 30500),
    voice_version    INTEGER     NOT NULL DEFAULT 0,
    voice_transcript TEXT        CHECK (char_length(voice_transcript) <= 1000),
    crosses_door     TEXT,                            -- server-computed (D-VAL R6)
    needs_move       BOOLEAN     NOT NULL DEFAULT FALSE,   -- R6.8: pin now inside an unsafe radius
    UNIQUE (hunt_id, position) DEFERRABLE INITIALLY DEFERRED
);

CREATE TABLE IF NOT EXISTS pp_shares (
    id              UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    hunt_id         UUID        NOT NULL REFERENCES pp_hunts(id) ON DELETE CASCADE,
    owner_account   UUID        NOT NULL REFERENCES parents(id),
    status          TEXT        NOT NULL CHECK (status IN ('pending_review','active','ended','revoked')),
    code_hash       TEXT,
    code_expires_at TIMESTAMPTZ,
    max_families    SMALLINT    NOT NULL DEFAULT 5 CHECK (max_families BETWEEN 1 AND 5),
    show_nickname   BOOLEAN     NOT NULL DEFAULT TRUE,
    nickname        TEXT        CHECK (char_length(nickname) BETWEEN 1 AND 20),
    snapshot        JSONB       NOT NULL,
    activated_at    TIMESTAMPTZ,
    access_until    TIMESTAMPTZ,                      -- activated_at + 7 days
    revoked_at      TIMESTAMPTZ,
    ended_at        TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (status <> 'active' OR access_until IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS pp_shares_code_idx ON pp_shares (code_hash) WHERE code_hash IS NOT NULL;
CREATE INDEX IF NOT EXISTS pp_shares_owner_idx ON pp_shares (owner_account);

CREATE TABLE IF NOT EXISTS pp_share_members (
    id            UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    share_id      UUID        NOT NULL REFERENCES pp_shares(id) ON DELETE CASCADE,
    guest_account UUID        NOT NULL REFERENCES parents(id),
    guest_label   TEXT        NOT NULL CHECK (char_length(guest_label) BETWEEN 1 AND 30),
    status        TEXT        NOT NULL CHECK (status IN ('requested','invited','approved','declined','left')),
    requested_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    decided_at    TIMESTAMPTZ,
    UNIQUE (share_id, guest_account)
);
CREATE INDEX IF NOT EXISTS pp_share_members_guest_idx ON pp_share_members (guest_account);

CREATE TABLE IF NOT EXISTS pp_share_voices (            -- share-owned voice copies, deleted at access end
    share_id  UUID NOT NULL REFERENCES pp_shares(id) ON DELETE CASCADE,
    clue_id   UUID NOT NULL,                          -- snapshot clue id
    voice_key TEXT NOT NULL,
    voice_ms  INTEGER NOT NULL,
    PRIMARY KEY (share_id, clue_id)
);

CREATE TABLE IF NOT EXISTS pp_family_links (
    id              UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    account_id      UUID        NOT NULL REFERENCES parents(id),
    peer_account_id UUID        NOT NULL REFERENCES parents(id),
    peer_label      TEXT        NOT NULL CHECK (char_length(peer_label) BETWEEN 1 AND 30),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (account_id, peer_account_id),
    CHECK (account_id <> peer_account_id)
);

CREATE TABLE IF NOT EXISTS pp_clue_holds (
    id         UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    share_id   UUID        NOT NULL REFERENCES pp_shares(id) ON DELETE CASCADE,
    clue_id    UUID,                                  -- snapshot clue id; NULL for title/map-name holds
    field      TEXT        NOT NULL CHECK (field IN ('text','voice','title')),
    reasons    TEXT[]      NOT NULL,                  -- PHONE, ADDRESS, UNSAFE_PLACE, RUDE, VOICE_UNREVIEWED
    status     TEXT        NOT NULL DEFAULT 'open' CHECK (status IN ('open','allowed','hidden')),
    decided_by UUID        REFERENCES admin_users(id) ON DELETE SET NULL,
    decided_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS pp_clue_holds_open_idx ON pp_clue_holds (created_at) WHERE status = 'open';

CREATE TABLE IF NOT EXISTS pp_plays (
    id               UUID PRIMARY KEY,                -- client-minted v4
    hunt_id          UUID        REFERENCES pp_hunts(id) ON DELETE SET NULL,
    share_id         UUID        REFERENCES pp_shares(id) ON DELETE SET NULL,
    player_account   UUID        NOT NULL REFERENCES parents(id),
    child_id         UUID        REFERENCES children(id) ON DELETE SET NULL,
    title_snapshot   TEXT        NOT NULL CHECK (char_length(title_snapshot) BETWEEN 1 AND 40),
    clue_count       SMALLINT    NOT NULL CHECK (clue_count BETWEEN 3 AND 11),
    found            SMALLINT    NOT NULL DEFAULT 0,
    crossed_layers   BOOLEAN     NOT NULL DEFAULT FALSE,
    started_at       TIMESTAMPTZ NOT NULL,
    last_progress_at TIMESTAMPTZ,
    finished_at      TIMESTAMPTZ,
    duration_s       INTEGER     CHECK (duration_s BETWEEN 0 AND 86400),
    CHECK (found BETWEEN 0 AND clue_count)
);
CREATE INDEX IF NOT EXISTS pp_plays_player_idx ON pp_plays (player_account, finished_at);

CREATE TABLE IF NOT EXISTS pp_blob_deletions (
    id         BIGSERIAL PRIMARY KEY,
    store      TEXT        NOT NULL CHECK (store IN ('private')),
    key        TEXT        NOT NULL,
    not_before TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    attempts   INTEGER     NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- ── Seeds ────────────────────────────────────────────────────────────────────
-- Artwork is uploaded later through the backoffice (svg_key stays NULL).
INSERT INTO pp_components (id, name, grp, app_tab, layer, w, h, is_path, unsafe, blocking, rotatable, connects, links_layer, sort) VALUES
    ('kupu', 'Kupu-kupu', 'hiasan', 'stiker', 'keduanya', 1, 1, FALSE, FALSE, FALSE, TRUE, FALSE, FALSE, 10),
    ('bunga', 'Bunga', 'hiasan', 'stiker', 'keduanya', 1, 1, FALSE, FALSE, FALSE, FALSE, FALSE, FALSE, 20),
    ('batu', 'Batu', 'hiasan', 'stiker', 'keduanya', 1, 1, FALSE, FALSE, FALSE, FALSE, FALSE, FALSE, 30),
    ('pohon', 'Pohon', 'alam', 'gambar', 'luar', 1, 1, FALSE, FALSE, FALSE, FALSE, FALSE, FALSE, 40),
    ('cemara', 'Cemara', 'alam', 'gambar', 'luar', 1, 1, FALSE, FALSE, FALSE, FALSE, FALSE, FALSE, 50),
    ('semak', 'Semak', 'alam', 'gambar', 'luar', 1, 1, FALSE, FALSE, FALSE, FALSE, FALSE, FALSE, 60),
    ('kolam', 'Kolam', 'alam', 'gambar', 'luar', 2, 1, FALSE, TRUE, FALSE, FALSE, FALSE, FALSE, 70),
    ('rumah', 'Rumah', 'bangunan', 'gambar', 'luar', 2, 2, FALSE, FALSE, FALSE, FALSE, FALSE, TRUE, 80),
    ('sekolah', 'Sekolah', 'bangunan', 'gambar', 'luar', 2, 2, FALSE, FALSE, FALSE, FALSE, FALSE, TRUE, 90),
    ('pagar', 'Pagar', 'bangunan', 'jalur', 'luar', 1, 1, TRUE, FALSE, FALSE, TRUE, TRUE, FALSE, 100),
    ('kotak_surat', 'Kotak surat', 'bangunan', 'gambar', 'luar', 1, 1, FALSE, FALSE, FALSE, FALSE, FALSE, FALSE, 110),
    ('ayunan', 'Ayunan', 'bermain', 'gambar', 'luar', 1, 1, FALSE, FALSE, FALSE, TRUE, FALSE, FALSE, 120),
    ('perosotan', 'Perosotan', 'bermain', 'gambar', 'luar', 1, 1, FALSE, FALSE, FALSE, TRUE, FALSE, FALSE, 130),
    ('bangku', 'Bangku', 'bermain', 'gambar', 'luar', 1, 1, FALSE, FALSE, FALSE, TRUE, FALSE, FALSE, 140),
    ('jalan_setapak', 'Jalan setapak', 'jalur', 'jalur', 'luar', 1, 1, TRUE, FALSE, FALSE, FALSE, TRUE, FALSE, 150),
    ('jalan_raya', 'Jalan raya', 'jalur', 'jalur', 'luar', 1, 1, TRUE, TRUE, FALSE, FALSE, TRUE, FALSE, 160),
    ('kasur', 'Kasur', 'perabot', 'perabot', 'dalam', 1, 2, FALSE, FALSE, FALSE, TRUE, FALSE, FALSE, 170),
    ('sofa', 'Sofa', 'perabot', 'perabot', 'dalam', 2, 1, FALSE, FALSE, FALSE, TRUE, FALSE, FALSE, 180),
    ('lemari', 'Lemari', 'perabot', 'perabot', 'dalam', 2, 1, FALSE, FALSE, TRUE, TRUE, FALSE, FALSE, 190),
    ('tv', 'Meja TV', 'perabot', 'perabot', 'dalam', 2, 1, FALSE, FALSE, FALSE, TRUE, FALSE, FALSE, 200),
    ('meja_makan', 'Meja makan', 'perabot', 'perabot', 'dalam', 2, 2, FALSE, FALSE, FALSE, TRUE, FALSE, FALSE, 210),
    ('meja_belajar', 'Meja belajar', 'perabot', 'perabot', 'dalam', 2, 1, FALSE, FALSE, FALSE, TRUE, FALSE, FALSE, 220),
    ('rak_buku', 'Rak buku', 'perabot', 'perabot', 'dalam', 2, 1, FALSE, FALSE, FALSE, TRUE, FALSE, FALSE, 230),
    ('karpet', 'Karpet', 'mainan', 'mainan', 'dalam', 3, 2, FALSE, FALSE, FALSE, TRUE, FALSE, FALSE, 240),
    ('kotak_mainan', 'Kotak mainan', 'mainan', 'mainan', 'dalam', 1, 1, FALSE, FALSE, FALSE, FALSE, FALSE, FALSE, 250),
    ('pot_tanaman', 'Tanaman', 'mainan', 'mainan', 'dalam', 1, 1, FALSE, FALSE, FALSE, FALSE, FALSE, FALSE, 260),
    ('kompor', 'Kompor', 'ruang', 'ruangan', 'dalam', 1, 1, FALSE, TRUE, FALSE, TRUE, FALSE, FALSE, 270),
    ('bak_mandi', 'Bak mandi', 'ruang', 'ruangan', 'dalam', 2, 1, FALSE, TRUE, FALSE, TRUE, FALSE, FALSE, 280),
    ('tangga', 'Tangga', 'ruang', 'ruangan', 'dalam', 1, 2, FALSE, TRUE, FALSE, TRUE, FALSE, FALSE, 290),
    ('kulkas', 'Kulkas', 'ruang', 'ruangan', 'dalam', 1, 1, FALSE, FALSE, TRUE, FALSE, FALSE, FALSE, 300),
    ('bendera', 'Bendera', 'penanda', 'penanda', 'keduanya', 1, 1, FALSE, FALSE, FALSE, FALSE, FALSE, FALSE, 310),
    ('peti', 'Peti harta', 'penanda', 'penanda', 'keduanya', 1, 1, FALSE, FALSE, FALSE, FALSE, FALSE, FALSE, 320)
ON CONFLICT (id) DO NOTHING;

INSERT INTO pp_bases (id, name, kind) VALUES
    ('halaman_v2', 'Halaman', 'outside'),
    ('denah_2kamar_v1', 'Denah 2 kamar', 'inside'),
    ('denah_sekolah_v1', 'Denah sekolah', 'inside')
ON CONFLICT (id) DO NOTHING;

INSERT INTO pp_templates (id, name, description, layers, doc, premium, status, sort) VALUES
    ('rumah_halaman', 'Rumah + halaman', 'Dalam rumah dan halaman, tersambung lewat pintu depan.', ARRAY['dalam', 'luar']::TEXT[],
     '{"schema":1,"name":"Rumah + halaman","template":"rumah_halaman","pack":{"id":"komponen","version":0},"grid":{"cols":14,"rows":18,"cell":25},"layers":[{"id":"dalam","kind":"inside","base":"denah_2kamar_v1","items":[{"id":"i1","c":"kasur","x":1,"y":1,"rot":0,"by":"parent","room":"r1"},{"id":"i2","c":"bak_mandi","x":7,"y":1,"rot":0,"by":"parent","room":"r2"},{"id":"i3","c":"kompor","x":11,"y":1,"rot":0,"by":"parent","room":"r3"},{"id":"i4","c":"sofa","x":3,"y":10,"rot":0,"by":"parent","room":"r4"}],"paths":[],"labels":[],"rooms":[{"id":"r1","name":"Kamar","kind":"kamar","rect":[0,0,6,7]},{"id":"r2","name":"Kamar mandi","kind":"kamar_mandi","rect":[6,0,4,4]},{"id":"r3","name":"Dapur","kind":"dapur","rect":[10,0,4,7]},{"id":"r4","name":"Ruang keluarga","kind":"ruang_keluarga","rect":[0,7,14,11]}],"strokes":[]},{"id":"luar","kind":"outside","base":"halaman_v2","items":[{"id":"i5","c":"rumah","x":3,"y":4,"rot":0,"by":"parent","links":"door_front"},{"id":"i6","c":"kolam","x":10,"y":3,"rot":0,"by":"parent"},{"id":"i7","c":"perosotan","x":9,"y":12,"rot":0,"by":"parent"},{"id":"i8","c":"bunga","x":6,"y":7,"rot":0,"by":"parent"}],"paths":[{"id":"p1","c":"jalan_setapak","pts":[[4,6],[5,11],[7,16]],"by":"parent"},{"id":"p2","c":"jalan_raya","pts":[[0,17],[13,17]],"by":"parent"}],"labels":[],"rooms":[],"strokes":[]}],"doors":[{"id":"door_front","a":{"layer":"dalam","x":7,"y":16},"b":{"layer":"luar","x":4,"y":6}}]}'::jsonb,
     FALSE, 'live', 10),
    ('dalam_rumah', 'Dalam rumah saja', 'Untuk apartemen atau bermain di dalam rumah.', ARRAY['dalam']::TEXT[],
     '{"schema":1,"name":"Dalam rumah saja","template":"dalam_rumah","pack":{"id":"komponen","version":0},"grid":{"cols":14,"rows":18,"cell":25},"layers":[{"id":"dalam","kind":"inside","base":"denah_2kamar_v1","items":[{"id":"i1","c":"kasur","x":1,"y":1,"rot":0,"by":"parent","room":"r1"},{"id":"i2","c":"kasur","x":8,"y":1,"rot":0,"by":"parent","room":"r2"},{"id":"i3","c":"sofa","x":3,"y":13,"rot":0,"by":"parent","room":"r5"},{"id":"i4","c":"kompor","x":12,"y":8,"rot":0,"by":"parent","room":"r4"}],"paths":[],"labels":[],"rooms":[{"id":"r1","name":"Kamar 1","kind":"kamar","rect":[0,0,7,7]},{"id":"r2","name":"Kamar 2","kind":"kamar","rect":[7,0,7,7]},{"id":"r3","name":"Kamar mandi","kind":"kamar_mandi","rect":[0,7,4,4]},{"id":"r4","name":"Dapur","kind":"dapur","rect":[10,7,4,5]},{"id":"r5","name":"Ruang keluarga","kind":"ruang_keluarga","rect":[0,11,14,7]}],"strokes":[]}],"doors":[]}'::jsonb,
     FALSE, 'live', 20),
    ('halaman', 'Halaman atau taman', 'Hanya luar rumah.', ARRAY['luar']::TEXT[],
     '{"schema":1,"name":"Halaman atau taman","template":"halaman","pack":{"id":"komponen","version":0},"grid":{"cols":14,"rows":18,"cell":25},"layers":[{"id":"luar","kind":"outside","base":"halaman_v2","items":[{"id":"i1","c":"pohon","x":2,"y":3,"rot":0,"by":"parent"},{"id":"i2","c":"bangku","x":10,"y":6,"rot":0,"by":"parent"},{"id":"i3","c":"bunga","x":4,"y":10,"rot":0,"by":"parent"},{"id":"i4","c":"ayunan","x":10,"y":13,"rot":0,"by":"parent"}],"paths":[{"id":"p1","c":"jalan_setapak","pts":[[7,0],[7,17]],"by":"parent"}],"labels":[],"rooms":[],"strokes":[]}],"doors":[]}'::jsonb,
     FALSE, 'live', 30),
    ('sekolah', 'Sekolah', 'Kelas, perpustakaan, kantin dan halaman sekolah.', ARRAY['dalam', 'luar']::TEXT[],
     '{"schema":1,"name":"Sekolah","template":"sekolah","pack":{"id":"komponen","version":0},"grid":{"cols":14,"rows":18,"cell":25},"layers":[{"id":"dalam","kind":"inside","base":"denah_sekolah_v1","items":[],"paths":[],"labels":[],"rooms":[{"id":"r1","name":"Kelas","kind":"kelas","rect":[0,0,7,8]},{"id":"r2","name":"Perpustakaan","kind":"perpustakaan","rect":[7,0,7,8]},{"id":"r3","name":"Toilet","kind":"toilet","rect":[0,8,4,4]},{"id":"r4","name":"Kantin","kind":"kantin","rect":[4,8,10,4]}],"strokes":[]},{"id":"luar","kind":"outside","base":"halaman_v2","items":[{"id":"i1","c":"sekolah","x":3,"y":4,"rot":0,"by":"parent","links":"door_front"},{"id":"i2","c":"ayunan","x":10,"y":10,"rot":0,"by":"parent"},{"id":"i3","c":"perosotan","x":8,"y":13,"rot":0,"by":"parent"}],"paths":[],"labels":[],"rooms":[],"strokes":[]}],"doors":[{"id":"door_front","a":{"layer":"dalam","x":7,"y":16},"b":{"layer":"luar","x":4,"y":6}}]}'::jsonb,
     TRUE, 'live', 40)
ON CONFLICT (id) DO NOTHING;

-- Draft until a recorded voice is attached (R6.6).
INSERT INTO pp_riddles (component_id, text, age_min, age_max, status)
SELECT v.component_id, v.text, v.age_min, v.age_max, 'draft' FROM (VALUES
    ('kasur', 'Aku empuk dan hangat, tempatmu tidur. Lihat di bawah bantalku!', 3, 6),
    ('kasur', 'Setiap malam kamu berbaring di atasku. Cari di bawah selimut!', 3, 6),
    ('kasur', 'Aku ada di kamarmu dan punya bantal. Intip di bawahnya!', 3, 6),
    ('sofa', 'Ayah dan Ibu suka duduk di aku sambil menonton. Intip di balik bantalku!', 3, 6),
    ('sofa', 'Aku panjang dan empuk, ada di ruang keluarga. Cari di bawahku!', 3, 6),
    ('sofa', 'Kalau capek, kamu bersandar di aku. Petunjuk ada di sela-selaku.', 3, 6),
    ('perosotan', 'Naik pelan-pelan, lalu meluncur. Cari di ujung bawahku!', 3, 6),
    ('perosotan', 'Aku licin dan berwarna kuning. Lihat di dekat tempat naikku!', 3, 6),
    ('perosotan', 'Cari aku: wuuush, anak-anak meluncur di aku!', 3, 6),
    ('bunga', 'Cari bunga warna-warni di dekat rumah!', 3, 6),
    ('bunga', 'Harta ada di antara bunga!', 3, 6),
    ('bunga', 'Bunga menyimpan rahasia. Lihat di baliknya!', 3, 6),
    ('tv', 'Aku memegang televisi. Cari di laci paling bawah!', 4, 8),
    ('pot_tanaman', 'Aku punya daun dan bunga, dan aku suka disiram. Lihat di belakangku!', 3, 6)
) AS v(component_id, text, age_min, age_max)
WHERE NOT EXISTS (SELECT 1 FROM pp_riddles r WHERE r.text = v.text);

INSERT INTO pp_hunt_ideas (name, steps, premium, status)
SELECT v.name, v.steps::jsonb, v.premium, 'live' FROM (VALUES
    ('Dari kamar ke halaman', '[{"component_id":"kasur","layer":"dalam"},{"component_id":"sofa","layer":"dalam"},{"component_id":"perosotan","layer":"luar"},{"component_id":"bunga","layer":"luar"}]', FALSE),
    ('Petualangan kamar', '[{"component_id":"kasur","layer":"dalam"},{"component_id":"rak_buku","layer":"dalam"},{"component_id":"kotak_mainan","layer":"dalam"}]', FALSE),
    ('Ulang tahun', '[{"component_id":"kasur","layer":"dalam"},{"component_id":"sofa","layer":"dalam"},{"component_id":"rak_buku","layer":"dalam"},{"component_id":"kotak_mainan","layer":"dalam"},{"component_id":"meja_makan","layer":"dalam"},{"component_id":"peti","layer":"dalam"}]', TRUE)
) AS v(name, steps, premium)
WHERE NOT EXISTS (SELECT 1 FROM pp_hunt_ideas i WHERE i.name = v.name);

INSERT INTO app_feature_flags (key, name, description, is_enabled) VALUES
    ('peta_petualangan', 'Peta Petualangan', 'Belajar › Peta Petualangan: peta bergambar dan perburuan harta.', FALSE),
    ('pp_sharing', 'Peta Petualangan: main bareng', 'Berbagi perburuan dengan keluarga lain lewat kode atau kirim langsung.', FALSE)
ON CONFLICT (key) DO NOTHING;
