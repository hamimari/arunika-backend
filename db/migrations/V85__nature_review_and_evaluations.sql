-- A species can be edited while it is live: every save is a new version, the
-- served version (current_version_id) only changes when an approver approves
-- the submitted one. submitted_version_id is the version waiting for review.
ALTER TABLE nature_species
    ADD COLUMN submitted_version_id UUID REFERENCES nature_species_versions(id) ON DELETE SET NULL,
    ADD COLUMN submitted_by         UUID REFERENCES admin_users(id),
    ADD COLUMN submitted_at         TIMESTAMPTZ;
CREATE INDEX idx_nature_species_pending ON nature_species (submitted_version_id) WHERE submitted_version_id IS NOT NULL;

-- Evaluation runs of a labelled photo set against providers. Per-item results
-- are kept as JSON (at most 1000 items) for the confusion list and for fitting
-- a calibration curve. No photo is stored, only its URL and the label.
CREATE TABLE nature_evaluations (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name        TEXT        NOT NULL,
    providers   TEXT[]      NOT NULL,
    status      TEXT        NOT NULL DEFAULT 'running' CHECK (status IN ('running','done','failed')),
    total       INTEGER     NOT NULL DEFAULT 0,
    done        INTEGER     NOT NULL DEFAULT 0,
    items       JSONB       NOT NULL DEFAULT '[]',
    metrics     JSONB       NOT NULL DEFAULT '[]',
    outcomes    JSONB       NOT NULL DEFAULT '[]',
    error       TEXT        NOT NULL DEFAULT '',
    created_by  UUID        REFERENCES admin_users(id),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at TIMESTAMPTZ
);
CREATE INDEX idx_nature_evaluations_created ON nature_evaluations (created_at DESC);
