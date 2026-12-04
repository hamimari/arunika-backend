-- V76: Berburu Huruf (letter hunt) — closed word bank, hunts, checks,
-- Kamus Rumahku metadata, letter mastery and the free daily quota.
-- Child photos are never stored here (only metadata).
-- Also: every basic Belajar Huruf letter becomes free (is_free dropped).

CREATE TABLE IF NOT EXISTS bh_pack_meta (
    id      SMALLINT PRIMARY KEY CHECK (id = 1),
    version INTEGER  NOT NULL
);
INSERT INTO bh_pack_meta (id, version) VALUES (1, 1) ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS bh_words (
    id             BIGSERIAL PRIMARY KEY,
    letter         CHAR(1)     NOT NULL CHECK (letter BETWEEN 'A' AND 'Z'),
    word           TEXT        NOT NULL,
    syllables      TEXT[]      NOT NULL,
    english        TEXT,
    synonyms       TEXT[]      NOT NULL DEFAULT '{}',
    model_labels   TEXT[]      NOT NULL,
    min_age        SMALLINT    NOT NULL DEFAULT 3,
    rare_letter    BOOLEAN     NOT NULL DEFAULT FALSE,
    unsafe         BOOLEAN     NOT NULL DEFAULT FALSE,
    status         TEXT        NOT NULL DEFAULT 'draft'
                       CHECK (status IN ('draft', 'review', 'live')),
    audio          JSONB       NOT NULL DEFAULT '{}'::jsonb,
    image_url      TEXT,
    image_asset_id UUID REFERENCES content_assets(id),
    pack_version   INTEGER     NOT NULL DEFAULT 1,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (word)
);
CREATE INDEX IF NOT EXISTS bh_words_letter_idx ON bh_words (letter, word);
CREATE INDEX IF NOT EXISTS bh_words_labels_idx ON bh_words USING GIN (model_labels);

CREATE TABLE IF NOT EXISTS bh_hunts (
    id         UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    child_id   UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    letter     CHAR(1)     NOT NULL,
    level      SMALLINT    NOT NULL CHECK (level BETWEEN 1 AND 3),
    syllable   TEXT,
    offline    BOOLEAN     NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS bh_hunts_child_idx ON bh_hunts (child_id, created_at DESC);

CREATE TABLE IF NOT EXISTS bh_checks (
    id             UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    child_id       UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    hunt_id        UUID        REFERENCES bh_hunts(id) ON DELETE CASCADE,
    letter         CHAR(1)     NOT NULL,
    level          SMALLINT    NOT NULL,
    source         TEXT        NOT NULL CHECK (source IN ('device', 'server', 'picker')),
    word_id        BIGINT      REFERENCES bh_words(id),
    outcome        TEXT        NOT NULL CHECK (outcome IN ('right', 'other_letter', 'unsafe', 'failed')),
    confidence     REAL,
    built          BOOLEAN     NOT NULL DEFAULT FALSE,
    reported       BOOLEAN     NOT NULL DEFAULT FALSE,
    actual_word_id BIGINT      REFERENCES bh_words(id),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS bh_checks_child_idx ON bh_checks (child_id, created_at DESC);
CREATE INDEX IF NOT EXISTS bh_checks_created_idx ON bh_checks (created_at);

CREATE TABLE IF NOT EXISTS bh_kamus (
    child_id UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    word_id  BIGINT      NOT NULL REFERENCES bh_words(id),
    first_at TIMESTAMPTZ NOT NULL,
    count    INTEGER     NOT NULL DEFAULT 1,
    PRIMARY KEY (child_id, word_id)
);

CREATE TABLE IF NOT EXISTS bh_letter_stats (
    child_id   UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    letter     CHAR(1)     NOT NULL,
    found      INTEGER     NOT NULL DEFAULT 0,
    built      INTEGER     NOT NULL DEFAULT 0,
    confusions JSONB       NOT NULL DEFAULT '{}'::jsonb,
    mastery    TEXT        NOT NULL DEFAULT 'belum' CHECK (mastery IN ('belum', 'belajar', 'lancar')),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (child_id, letter)
);

-- One counted free hunt per child per Asia/Jakarta day.
CREATE TABLE IF NOT EXISTS bh_hunt_quota (
    child_id UUID NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    day      DATE NOT NULL,
    hunt_id  UUID NOT NULL,
    PRIMARY KEY (child_id, day)
);

-- On-device labels that matched no word ("Kata yang dicari tapi belum ada").
CREATE TABLE IF NOT EXISTS bh_missing_labels (
    label    TEXT NOT NULL,
    child_id UUID NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    day      DATE NOT NULL,
    PRIMARY KEY (label, child_id, day)
);

INSERT INTO app_feature_flags (key, name, description, is_enabled) VALUES
    ('bh_enabled', 'Berburu Huruf',
     'The Berburu Huruf mission card, Kamus Rumahku and parent report in Belajar Huruf.',
     FALSE)
ON CONFLICT (key) DO NOTHING;

-- Every basic letter is free: the single free sample letter goes away.
DROP INDEX IF EXISTS one_free_letter;
ALTER TABLE letters DROP COLUMN IF EXISTS is_free;

-- Starter word bank. Safe words wait in 'review' for a PAUD teacher and
-- audio; unsafe ones are live so the device can recognise them and answer
-- "minta Ayah atau Ibu".
INSERT INTO bh_words (letter, word, syllables, english, model_labels, rare_letter, unsafe, status) VALUES
    ('A', 'apel',      '{a,pel}',          'apple',        '{apple,fruit}',                         FALSE, FALSE, 'review'),
    ('A', 'ayam',      '{a,yam}',          'chicken',      '{chicken,poultry,bird}',                FALSE, FALSE, 'review'),
    ('A', 'anjing',    '{an,jing}',        'dog',          '{dog,puppy}',                           FALSE, FALSE, 'review'),
    ('B', 'bola',      '{bo,la}',          'ball',         '{ball,soccer ball,toy ball}',           FALSE, FALSE, 'review'),
    ('B', 'buku',      '{bu,ku}',          'book',         '{book,notebook,picture book}',          FALSE, FALSE, 'review'),
    ('B', 'bantal',    '{ban,tal}',        'pillow',       '{pillow,cushion}',                      FALSE, FALSE, 'review'),
    ('B', 'botol',     '{bo,tol}',         'bottle',       '{bottle,water bottle}',                 FALSE, FALSE, 'review'),
    ('B', 'boneka',    '{bo,ne,ka}',       'doll',         '{doll,teddy bear,stuffed toy}',         FALSE, FALSE, 'review'),
    ('B', 'baju',      '{ba,ju}',          'shirt',        '{shirt,t-shirt,clothing}',              FALSE, FALSE, 'review'),
    ('B', 'bawang',    '{ba,wang}',        'onion',        '{onion,garlic,shallot}',                FALSE, FALSE, 'review'),
    ('B', 'blender',   '{blen,der}',       'blender',      '{blender,mixer}',                       FALSE, TRUE,  'live'),
    ('C', 'cangkir',   '{cang,kir}',       'cup',          '{cup,mug}',                             FALSE, FALSE, 'review'),
    ('C', 'celana',    '{ce,la,na}',       'trousers',     '{jeans,trousers,shorts}',               FALSE, FALSE, 'review'),
    ('C', 'cermin',    '{cer,min}',        'mirror',       '{mirror}',                              FALSE, FALSE, 'review'),
    ('D', 'daun',      '{da,un}',          'leaf',         '{leaf,plant}',                          FALSE, FALSE, 'review'),
    ('D', 'dompet',    '{dom,pet}',        'wallet',       '{wallet,purse}',                        FALSE, FALSE, 'review'),
    ('E', 'ember',     '{em,ber}',         'bucket',       '{bucket}',                              FALSE, FALSE, 'review'),
    ('G', 'gelas',     '{ge,las}',         'glass',        '{glass,drinking glass,tumbler}',        FALSE, FALSE, 'review'),
    ('G', 'garpu',     '{gar,pu}',         'fork',         '{fork}',                                FALSE, FALSE, 'review'),
    ('G', 'gitar',     '{gi,tar}',         'guitar',       '{guitar}',                              FALSE, FALSE, 'review'),
    ('G', 'gunting',   '{gun,ting}',       'scissors',     '{scissors}',                            FALSE, TRUE,  'live'),
    ('H', 'handuk',    '{han,duk}',        'towel',        '{towel}',                               FALSE, FALSE, 'review'),
    ('H', 'helm',      '{helm}',           'helmet',       '{helmet}',                              FALSE, FALSE, 'review'),
    ('I', 'ikan',      '{i,kan}',          'fish',         '{fish}',                                FALSE, FALSE, 'review'),
    ('J', 'jam',       '{jam}',            'clock',        '{clock,watch,alarm clock}',             FALSE, FALSE, 'review'),
    ('J', 'jeruk',     '{je,ruk}',         'orange',       '{orange,citrus}',                       FALSE, FALSE, 'review'),
    ('J', 'jaket',     '{ja,ket}',         'jacket',       '{jacket,coat}',                         FALSE, FALSE, 'review'),
    ('K', 'kursi',     '{kur,si}',         'chair',        '{chair,stool}',                         FALSE, FALSE, 'review'),
    ('K', 'kucing',    '{ku,cing}',        'cat',          '{cat,kitten}',                          FALSE, FALSE, 'review'),
    ('K', 'kunci',     '{kun,ci}',         'key',          '{key}',                                 FALSE, FALSE, 'review'),
    ('K', 'kertas',    '{ker,tas}',        'paper',        '{paper}',                               FALSE, FALSE, 'review'),
    ('L', 'lampu',     '{lam,pu}',         'lamp',         '{lamp,light bulb}',                     FALSE, FALSE, 'review'),
    ('L', 'lemari',    '{le,ma,ri}',       'cupboard',     '{cupboard,wardrobe,cabinet}',           FALSE, FALSE, 'review'),
    ('L', 'lilin',     '{li,lin}',         'candle',       '{candle}',                              FALSE, TRUE,  'live'),
    ('M', 'meja',      '{me,ja}',          'table',        '{table,desk}',                          FALSE, FALSE, 'review'),
    ('M', 'mobil',     '{mo,bil}',         'car',          '{car,toy car,vehicle}',                 FALSE, FALSE, 'review'),
    ('M', 'mangkuk',   '{mang,kuk}',       'bowl',         '{bowl}',                                FALSE, FALSE, 'review'),
    ('N', 'nasi',      '{na,si}',          'rice',         '{rice}',                                FALSE, FALSE, 'review'),
    ('N', 'nanas',     '{na,nas}',         'pineapple',    '{pineapple}',                           FALSE, FALSE, 'review'),
    ('O', 'obeng',     '{o,beng}',         'screwdriver',  '{screwdriver}',                         FALSE, TRUE,  'live'),
    ('P', 'piring',    '{pi,ring}',        'plate',        '{plate,dish}',                          FALSE, FALSE, 'review'),
    ('P', 'pisang',    '{pi,sang}',        'banana',       '{banana}',                              FALSE, FALSE, 'review'),
    ('P', 'pensil',    '{pen,sil}',        'pencil',       '{pencil,crayon}',                       FALSE, FALSE, 'review'),
    ('P', 'payung',    '{pa,yung}',        'umbrella',     '{umbrella}',                            FALSE, FALSE, 'review'),
    ('P', 'pisau',     '{pi,sau}',         'knife',        '{knife}',                               FALSE, TRUE,  'live'),
    ('R', 'roti',      '{ro,ti}',          'bread',        '{bread,toast}',                         FALSE, FALSE, 'review'),
    ('S', 'sendok',    '{sen,dok}',        'spoon',        '{spoon}',                               FALSE, FALSE, 'review'),
    ('S', 'sepatu',    '{se,pa,tu}',       'shoe',         '{shoe,sneakers,footwear}',              FALSE, FALSE, 'review'),
    ('S', 'stopkontak','{stop,kon,tak}',   'power socket', '{power socket,outlet,plug}',            FALSE, TRUE,  'live'),
    ('T', 'topi',      '{to,pi}',          'hat',          '{hat,cap}',                             FALSE, FALSE, 'review'),
    ('T', 'tas',       '{tas}',            'bag',          '{bag,backpack,handbag}',                FALSE, FALSE, 'review'),
    ('T', 'telur',     '{te,lur}',         'egg',          '{egg}',                                 FALSE, FALSE, 'review'),
    ('T', 'televisi',  '{te,le,vi,si}',    'television',   '{television,tv,monitor}',               FALSE, FALSE, 'review'),
    ('U', 'ubi',       '{u,bi}',           'sweet potato', '{sweet potato,potato}',                 FALSE, FALSE, 'review'),
    ('W', 'wortel',    '{wor,tel}',        'carrot',       '{carrot}',                              FALSE, FALSE, 'review'),
    ('W', 'wajan',     '{wa,jan}',         'wok',          '{wok,frying pan,pan}',                  FALSE, FALSE, 'review'),
    ('Y', 'yoyo',      '{yo,yo}',          'yo-yo',        '{yo-yo}',                               TRUE,  FALSE, 'review')
ON CONFLICT (word) DO NOTHING;
