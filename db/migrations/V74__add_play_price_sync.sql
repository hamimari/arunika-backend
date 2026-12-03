-- products.price_idr / premium_packages.price_idr are the price the user
-- pays, PPN included. These columns record what was pushed to Google Play.
ALTER TABLE products
    ADD COLUMN play_price_net_idr   BIGINT,
    ADD COLUMN play_price_gross_idr BIGINT,
    ADD COLUMN play_sync_status     TEXT NOT NULL DEFAULT 'NOT_MAPPED'
        CHECK (play_sync_status IN ('NOT_MAPPED', 'PENDING', 'SYNCED', 'MISMATCH', 'FAILED')),
    ADD COLUMN play_sync_error      TEXT,
    ADD COLUMN play_synced_at       TIMESTAMPTZ;

ALTER TABLE premium_packages
    ADD COLUMN play_price_net_idr   BIGINT,
    ADD COLUMN play_price_gross_idr BIGINT,
    ADD COLUMN play_sync_status     TEXT NOT NULL DEFAULT 'NOT_MAPPED'
        CHECK (play_sync_status IN ('NOT_MAPPED', 'PENDING', 'SYNCED', 'MISMATCH', 'FAILED')),
    ADD COLUMN play_sync_error      TEXT,
    ADD COLUMN play_synced_at       TIMESTAMPTZ;

UPDATE products SET play_sync_status = 'PENDING'
    WHERE COALESCE(TRIM(play_product_id), '') <> '';
-- Subscriptions are not synced yet (phase 2).
UPDATE premium_packages SET play_sync_status = 'PENDING'
    WHERE COALESCE(TRIM(play_product_id), '') <> '' AND type = 'content';

INSERT INTO app_feature_flags (key, name, description, is_enabled) VALUES
    ('play_price_sync', 'Sinkron harga ke Google Play',
     'Push backoffice prices (PPN included) to Google Play when they are saved.',
     FALSE)
ON CONFLICT (key) DO NOTHING;
