-- Every temporary Tanya Alam photo upload is recorded here so the purge job can
-- delete the object within 24 hours whatever happened to it: never identified,
-- kept for a retry, or its account since deleted. There is deliberately no
-- foreign key to children: deleting an account must not hide an object that is
-- still in storage. The row holds only the key and the child id and is removed
-- with the object.
CREATE TABLE nature_uploads (
    photo_key  TEXT        PRIMARY KEY,
    child_id   UUID        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_nature_uploads_created ON nature_uploads (created_at);
