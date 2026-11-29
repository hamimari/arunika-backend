<!-- Source: https://claude.ai/artifact/ELvwN3iFKUSULBNsgWJCj1 (rev 8), exported 2026-11-29. Embedded diagrams replaced by placeholders. -->

# RFC — Masuk dengan Google

Nov 27, 2026 · @Hamim

## Summary and decisions

The app gets a Google ID token on the phone and sends it to the Go backend. The backend verifies it and returns either our usual JWT session or a short-lived sign-up ticket for Lengkapi profil. This RFC implements the [PRD](https://claude.ai/artifact/3rQCdcNxcdxBcCKPniWXBP).

| Decision | Choice | Why |
| --- | --- | --- |
| Client SDK | `google_sign_in` 7.x (Credential Manager on Android) | Official plugin; returns an ID token for our server client ID |
| Server verification | `google.golang.org/api/idtoken` with audience = web client ID | Checks signature, `iss`, `aud` and `exp` against Google's keys |
| Identity key | Google `sub`, unique per provider | Emails can change; `sub` doesn't |
| Data model | New `user_identities` table; `users.password_hash` nullable | Room for Apple later without new columns |
| Account linking | Automatic when both emails are verified and match | Email sign-up already verifies; Google requires `email_verified` |
| Unfinished sign-up | Signed ticket (15 min) instead of a half-made user | No orphan rows; restart is one tap |
| Scopes | `openid email profile` only | Drive is asked later by Momen Tumbuh |
| Google tokens | Not stored on phone or server | Nothing to leak; we only need identity once |
| Platforms | Android only; no iOS OAuth client yet | Apple sign-in is required only when iOS ships |

## Architecture

[embedded content: architecture · app, Google, Go API, Postgres]

The phone only collects the token. The Go API verifies it against Google's cached keys, applies the link rules, and is the only component that writes identities.

## Key flow

[embedded content: new-user sign-in sequence · two API calls]

A returning or auto-linked user stops after the first API call with a session. A new user gets a one-time ticket, and everything is written in one transaction on the second call.

## Flutter app

**Package and setup**

- `google_sign_in: ^7.x`. At startup call `GoogleSignIn.instance.initialize(serverClientId: <WEB_CLIENT_ID>)` once. The value comes from `--dart-define` per flavour (dev, staging, prod).
- On tap: `final account = await GoogleSignIn.instance.authenticate();`, then read `account.authentication.idToken` and POST it with Dio. Request no extra scopes.
- Catch `GoogleSignInException`: `canceled` returns to idle silently (R1.3); other codes show the error banner.
- Skip `attemptLightweightAuthentication()` at startup. Our own JWT already keeps the user signed in, and an automatic Google prompt on launch would confuse parents.
- On logout, call `GoogleSignIn.instance.signOut()` so the account picker appears next time (R8.2).

**Routes (GoRouter)**

| Route | Screen | Board |
| --- | --- | --- |
| `/masuk` | Login | LgMasuk |
| `/daftar` | Email sign-up (no address) | LgDaftar |
| `/daftar/lengkapi` | Lengkapi profil; needs a `signupTicket` in state | LgLengkapi |
| `/masuk/lupa` | Forgot password | LgLupa |
| `/profil/keamanan` | Keamanan akun | LgKeamanan |

The redirect sends `needs_profile` to `/daftar/lengkapi`. If the ticket has expired or is missing, it goes back to `/masuk`.

**Blocs**

- `AuthBloc` (existing) gains these events:
  - `GoogleSignInRequested`, with states `GoogleSigningIn`, `Authenticated(linked: bool)`, `NeedsProfile(ticket, prefill)` and `AuthFailure(reason)`.
  - `Authenticated(linked: true)` shows the one-time linked dialog on Beranda.
- `CompleteSignupCubit` holds the form (name, child, consent) and submits it with the ticket.
- `LoginMethodsCubit` loads, links and unlinks methods for Keamanan akun. It runs the re-auth step (R7) before unlink and delete.

**Offline**

Google sign-in needs a network. With no connection, the Google button shows the R1.3 error immediately and doesn't open the picker.

**Invite links**

An invite deep link stores the invite code before login and passes it to `/auth/google` and `/auth/complete-signup`. The backend then joins the inviting family instead of creating a new one (R3.7).

## Go backend

**Tables (PostgreSQL, GORM migrations)**

```sql
-- new
CREATE TABLE user_identities (
  id               BIGSERIAL PRIMARY KEY,
  user_id          BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  provider         TEXT   NOT NULL,            -- 'password' | 'google' (later 'apple')
  provider_subject TEXT   NOT NULL,            -- Google sub; for 'password' = lower(email)
  email            TEXT,
  email_verified   BOOLEAN NOT NULL DEFAULT false,
  linked_via       TEXT   NOT NULL,            -- 'signup' | 'settings' | 'auto_link' | 'migration'
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  last_used_at     TIMESTAMPTZ,
  UNIQUE (provider, provider_subject),
  UNIQUE (user_id, provider)
);

CREATE TABLE user_consents (
  id          BIGSERIAL PRIMARY KEY,
  user_id     BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind        TEXT NOT NULL,                   -- 'terms' | 'privacy' | 'child_data'
  version     TEXT NOT NULL,
  channel     TEXT NOT NULL,                   -- 'google_signup' | 'email_signup' | 'invite'
  accepted_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE auth_events (                     -- sign-in history, 90-day retention
  id BIGSERIAL PRIMARY KEY, user_id BIGINT, provider TEXT, result TEXT,
  reason TEXT, device TEXT, ip_hash TEXT, created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- changed
ALTER TABLE users ALTER COLUMN password_hash DROP NOT NULL;
ALTER TABLE users ALTER COLUMN address DROP NOT NULL;   -- address leaves sign-up
```

**Migration.** Every existing user gets one `password` identity row (`linked_via = 'migration'`, `email_verified` copied from `users`). Existing T&C acceptance moves into `user_consents` with `channel = 'email_signup'`. Login keeps reading `users.password_hash`; the identity row is for listing methods and the link rules.

**Endpoints**

| Method + path | Body | Returns |
| --- | --- | --- |
| `POST /auth/google` | `id_token`, `invite_code?` | `200 {session}` with `linked: bool`, or `200 {needs_profile, signup_ticket, prefill{name,email}}` |
| `POST /auth/complete-signup` | `signup_ticket`, `full_name`, `child{...}?`, `consents[]`, `invite_code?` | `201 {session}` |
| `GET /me/login-methods` |  | list of methods (no secrets) |
| `POST /me/login-methods/google` | `id_token` | `204`; `409` if that Google account belongs to someone else |
| `DELETE /me/login-methods/:provider` | needs a recent re-auth | `204`; `409` if it's the last method |
| `POST /me/password` | `new_password`; needs a recent re-auth if one exists | `204` (also creates the `password` identity) |
| `POST /auth/reauth` | `id_token` or `password` | `200 {reauth_token}` valid 5 min |
| `POST /auth/forgot-password` | `email` | always `202` (R5) |

**`POST /auth/google` logic**

1. `payload, err := idtoken.Validate(ctx, idToken, cfg.GoogleWebClientID)`. Reject on error. Use one long-lived `idtoken.NewValidator` so Google's public keys are cached.
2. Require `payload.Claims["email_verified"] == true`. Read `sub = payload.Subject`, `email`, `name`.
3. Look up `user_identities(provider='google', provider_subject=sub)`. Found: issue the session, update `last_used_at`, done.
4. Otherwise, look up the user by `lower(email)`. If that user's email is verified, insert a google identity (`linked_via='auto_link'`), issue the session with `linked: true`, and queue the "Google terhubung" email. If the email exists but isn't verified, return `409 {needs_password_to_link}` (PRD R2.4).
5. Otherwise, return `needs_profile` with a signup ticket: an HS256 JWT, 15 min, claims `sub`, `email`, `name`, `nonce`. Store the nonce in Redis/Postgres so each ticket is used once.

**`POST /auth/complete-signup`.** Verify the ticket and spend its nonce. Then, in one transaction, create `users`, the google identity (`linked_via='signup'`), `user_consents` rows, and either the family with Pemilik + the first child (Keluarga RFC) or the invite join. Return the session. If the `sub` was linked in the meantime, return `409` and let the app retry `/auth/google`.

**Email sign-up.** Same as today without address, writing `user_consents` and a `password` identity row.

## Rate limits and abuse

These limits are proposals; tune them after launch.

| Endpoint | Limit | Key |
| --- | --- | --- |
| `POST /auth/google` | 20 / min | IP |
| `POST /auth/complete-signup` | 5 / 15 min | IP; plus one use per ticket |
| `POST /auth/forgot-password` | 3 / hour | email; plus 20 / hour per IP |
| `POST /auth/reauth` | 5 tries, then 15 min lock | user |

Sign-up still respects the family limits from the Keluarga RFC (6 children, 5 adults), and invite codes stay single use.

## Privacy, cost and observability

**Privacy**

- We store `sub`, email and name from Google. We don't store the photo URL, the ID token or any Google access or refresh token.
- `user_consents` is append-only. New T&C versions add rows and never overwrite old ones.
- `auth_events` stores a hashed IP and the device model, kept 90 days. Its job is support and abuse detection, nothing else.
- Deleting an account cascades to identities, consents and events (events are kept anonymised for 90 days).

**Cost**

Google sign-in and token verification are free. The only network call is fetching Google's public keys, which the validator caches. The extra cost is negligible.

**Observability**

- Counters: `auth_google_total{result=ok|new|auto_link|rejected|error}`, `auth_complete_signup_total{result}`, `auth_forgot_total{type}`.
- Funnel events from the app: `google_tap`, `google_canceled`, `needs_profile_shown`, `complete_signup_ok`, `linked_dialog_shown`.
- Alert if `rejected / total` exceeds 2% over 15 minutes. This usually means a wrong audience or missing SHA-1 after a release.
- Logs never contain tokens or full emails (mask them as `a•••@gmail.com`).

## Rollout, testing and open questions

**Google Cloud setup (one project per environment)**

1. OAuth consent screen: app name "arunika", logo, privacy policy and T&C links, support email, and the authorised domain. Basic scopes only, so no sensitive-scope review is needed.
2. A **Web** OAuth client. Its ID is `serverClientId` in the app and the audience checked in Go.
3. An **Android** OAuth client per package name, with the SHA-1 of the debug key, the upload key **and** the Play App Signing key (from Play Console › App integrity).

**Rollout**

1. Ship the backend: migrations, endpoints, and `google_login_enabled = false`. Run the migration that creates `password` identities. Make address optional.
2. Release the app to the internal track. Test with a Play-signed build.
3. Turn the flag on for the internal track, then roll out 10% → 50% → 100% of Android users while watching the rejection alert.
4. Release the address removal in the same app version. The server already accepts sign-ups without an address.

**Testing**

- Unit tests on the `/auth/google` branches: linked, auto-link, unverified email, new user, `email_verified=false`, wrong audience, expired token.
- A race test: two `complete-signup` calls with the same ticket give one success and one `409`.
- Integration tests with a stubbed validator, plus one real-token smoke test per environment.
- Manual: cancel the picker, airplane mode, no Google account on the phone, two Google accounts, invite link + Google, logout then the picker shows again.

**Open questions**

- Where should signup ticket nonces live: Redis (if it's already in the stack) or a Postgres table?
- Does Keranjang Belanja already collect an address at checkout, or does it need a new screen?
- Is the 5-minute re-auth window right for transferring Pemilik?
