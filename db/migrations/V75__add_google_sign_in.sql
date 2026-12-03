-- Masuk dengan Google (docs/rfc/masuk-dengan-google.md, OpenSpec change
-- add-google-sign-in). Every statement is safe to re-apply.

-- ─── Sign-in identities ──────────────────────────────────────────────────────
-- One row per way a parent can sign in. A Google account is identified by its
-- stable `sub`, never by email (emails change). For 'password' the subject is
-- lower(email), so one address can back at most one password identity.
--
-- Not ON DELETE CASCADE: account deletion anonymises the parents row instead
-- of removing it, so AccountDeletionService deletes these rows explicitly.
-- The live credential for password login stays in parents.password; this
-- table lists methods and enforces the linking rules.
CREATE TABLE IF NOT EXISTS user_identities (
    id               UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id          UUID        NOT NULL REFERENCES parents(id),
    provider         VARCHAR(20) NOT NULL CHECK (provider IN ('password', 'google')),
    provider_subject VARCHAR(255) NOT NULL,
    email            VARCHAR(255),
    email_verified   BOOLEAN     NOT NULL DEFAULT false,
    linked_via       VARCHAR(20) NOT NULL
        CHECK (linked_via IN ('signup', 'settings', 'auto_link', 'password_confirm', 'migration')),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at     TIMESTAMPTZ,
    CONSTRAINT uq_user_identities_provider_subject UNIQUE (provider, provider_subject),
    CONSTRAINT uq_user_identities_user_provider    UNIQUE (user_id, provider)
);

-- ─── Sign-in history (backoffice "Riwayat masuk", 90-day retention) ──────────
-- user_id is nullable: failed attempts for unknown emails have no user, and
-- account deletion anonymises rows by clearing it. Only a salted hash of the
-- IP is kept. Pruned daily by the server (AuthEventService.Prune).
CREATE TABLE IF NOT EXISTS auth_events (
    id         UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID,
    provider   VARCHAR(20) NOT NULL,
    result     VARCHAR(20) NOT NULL,
    reason     VARCHAR(100),
    device     VARCHAR(128),
    ip_hash    VARCHAR(64),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_auth_events_user_created
    ON auth_events (user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_auth_events_created
    ON auth_events (created_at);

-- ─── Consent channel ─────────────────────────────────────────────────────────
-- Extends the existing append-only user_consents (V60) instead of adding a
-- second consent table. Rows that predate this column were all written by
-- email sign-up or the in-app re-consent screen, which cannot be told apart;
-- the column default labels them 'email_signup', as the RFC's migration asks.
ALTER TABLE user_consents
    ADD COLUMN IF NOT EXISTS channel VARCHAR(20) NOT NULL DEFAULT 'email_signup';

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint WHERE conname = 'chk_user_consents_channel'
  ) THEN
    ALTER TABLE user_consents ADD CONSTRAINT chk_user_consents_channel
      CHECK (channel IN ('email_signup', 'google_signup', 'invite', 'in_app'));
  END IF;
END $$;

-- ─── Proven email verification ───────────────────────────────────────────────
-- V55 set email_verified = true on every account that existed then, whether or
-- not anyone had proven control of the address. Automatic Google linking must
-- not trust that flag: an account registered with someone else's address
-- before V55 would capture that person's later Google sign-in. So linking
-- keys off this column instead, which is set only by real proof (a consumed
-- verification token, a Google-verified sign-up, or a password-confirmed
-- link). It is deliberately left NULL for every existing row.
ALTER TABLE parents ADD COLUMN IF NOT EXISTS email_verified_at TIMESTAMPTZ;

-- ─── Accounts without a password or city ─────────────────────────────────────
-- Google-only parents have no password, and sign-up no longer asks for an
-- address or city. Dropping NOT NULL is a no-op when already dropped.
ALTER TABLE parents ALTER COLUMN password DROP NOT NULL;
ALTER TABLE parents ALTER COLUMN city DROP NOT NULL;

-- ─── Backfill: one password identity per existing account ────────────────────
-- Deleted (anonymised) accounts are skipped. If two live accounts differ only
-- in the case of their email, only the first gets a row; the other still signs
-- in (login reads parents.password) and is listed via the same fallback.
INSERT INTO user_identities (user_id, provider, provider_subject, email, email_verified, linked_via)
SELECT p.id, 'password', lower(p.email_address), p.email_address, p.email_verified, 'migration'
  FROM parents p
 WHERE p.is_deleted = false
   AND COALESCE(p.password, '') <> ''
ORDER BY p.created_at, p.id
ON CONFLICT DO NOTHING;

-- ─── Remote switch, off until the app ships ──────────────────────────────────
INSERT INTO app_feature_flags (key, name, description, is_enabled) VALUES
    ('google_login', 'Masuk dengan Google',
     'Google sign-up, login and linking. Also turns on re-auth before account deletion.',
     FALSE)
ON CONFLICT (key) DO NOTHING;
