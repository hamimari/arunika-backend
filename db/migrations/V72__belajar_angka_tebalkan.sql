-- V72: Tebalkan angka. Kenal Angka gains 0 ("nol", not free) so the digits
-- 0–9 can be traced, and a child's traced digits are kept. A number's
-- tracing guide lives in its draft/content JSON under "tebalkan".

ALTER TABLE angka_numbers DROP CONSTRAINT IF EXISTS angka_numbers_value_check;
ALTER TABLE angka_numbers ADD CONSTRAINT angka_numbers_value_check CHECK (value BETWEEN 0 AND 20);

INSERT INTO angka_numbers (value, is_free, draft)
VALUES (0, FALSE, jsonb_build_object('name', 'nol', 'audio_asset_id', NULL, 'object_id', NULL))
ON CONFLICT (value) DO NOTHING;

CREATE TABLE angka_tracing_progress (
    child_id     UUID        NOT NULL REFERENCES children(id) ON DELETE CASCADE,
    digit        SMALLINT    NOT NULL CHECK (digit BETWEEN 0 AND 9),
    completed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (child_id, digit)
);
