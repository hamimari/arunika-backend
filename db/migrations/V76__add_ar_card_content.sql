-- Learning content shown on the AR card detail page. All optional: an existing
-- card keeps working with empty values.
ALTER TABLE ar_cards ADD COLUMN IF NOT EXISTS english_name      TEXT  NOT NULL DEFAULT '';
ALTER TABLE ar_cards ADD COLUMN IF NOT EXISTS english_audio_url TEXT  NOT NULL DEFAULT '';
ALTER TABLE ar_cards ADD COLUMN IF NOT EXISTS habitat           TEXT  NOT NULL DEFAULT '';
ALTER TABLE ar_cards ADD COLUMN IF NOT EXISTS food              TEXT  NOT NULL DEFAULT '';
ALTER TABLE ar_cards ADD COLUMN IF NOT EXISTS height            TEXT  NOT NULL DEFAULT '';
-- Ordered list of {text, icon, audio_url}; read and written with its card.
ALTER TABLE ar_cards ADD COLUMN IF NOT EXISTS facts             JSONB NOT NULL DEFAULT '[]'::jsonb;
