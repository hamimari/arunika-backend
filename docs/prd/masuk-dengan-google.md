<!-- Source: https://claude.ai/artifact/3rQCdcNxcdxBcCKPniWXBP (rev 10), exported 2026-11-29. Embedded diagram replaced by a placeholder. -->

# PRD — Masuk dengan Google

Nov 27, 2026 · @Hamim

## Summary

Parents can sign up and log in with their Google account, next to the existing email + password. This release is Android only.

- **Sign-up is two steps:** tap "Lanjutkan dengan Google", then fill one "Lengkapi profil" screen. That screen has the child's details and the T&C checkbox, and the name is pre-filled from Google.
- **Returning users** sign in with one tap and land on Beranda.
- **Existing email accounts** link automatically when the Google email matches. Email sign-up already verifies the address, so this is safe.
- **Address is removed from sign-up** for everyone (Google and email). It is asked at checkout or for printed products instead.
- **Not in this release:** Apple sign-in, which ships with the iOS app. Phone OTP is not used.

Designs: the "Masuk dengan Google" rows on the [design canvas](https://claude.ai/artifact/8BTpA9DGeXr8UJyzKTPtRX#artboard-LgMasuk).

## Problem and goals

Today's sign-up asks for 8 inputs on one form: full name, email, password, address, the child's name, birth date and gender, plus the T&C checkbox. After that, the parent still has to verify their email. Each field and the password step lose parents before they ever see the app.

**Goals**

1. More visitors who start sign-up end up with a family account.
2. New Google users finish sign-up in under 60 seconds.
3. Fewer "forgot password" requests and support tickets about logins.
4. Existing email users can add Google without creating a second account.

**Non-goals**

- Apple sign-in, phone OTP, and other social logins (Facebook, TikTok).
- Accounts for children. Children stay profiles inside the family.
- Using Google data beyond name, email and photo. No contacts, no Drive at login.

## Users and scenarios

The users are parents and caregivers on Android. Children never see these screens: Mode Anak and child devices skip login entirely.

[embedded content: Google sign-in routing · 2 decisions, 3 outcomes]

The server decides the route from the verified token. Only a Google account that is neither linked nor matched to a verified email reaches Lengkapi profil.

- **New parent (Rahma, new to arunika):** taps "Lanjutkan dengan Google" and picks rahma.putri@gmail.com. On Lengkapi profil she adds hamiz (4 years old) and ticks T&C. The family is created with her as Pemilik, and she lands on Beranda.
- **Existing email user:** signs in with Google using bunda.rahma@gmail.com, which already has a verified email account. Google is linked to that account automatically, and she sees a one-time "Akun Google kamu sudah terhubung" message. Her family data is unchanged.
- **Returning Google user:** one tap, straight to Beranda.
- **Google-only user who taps "Lupa password":** sees the same "Cek email kamu" screen as everyone else. The email explains that her account uses Google and has no password to reset.
- **Invited second parent (Ayah):** opens an invite link and signs in with Google. He joins the inviting family without creating a family of his own, following the existing Keluarga invite rules.
- **Caregiver (Nenek Sri):** same as Ayah, joining with the Pengasuh role.

## Scope

| Item | Launch | Later |
| --- | --- | --- |
| Google sign-up and login (Android) | Yes |  |
| Lengkapi profil step for new Google users | Yes |  |
| Automatic linking when a verified email matches | Yes |  |
| Address removed from sign-up (all users) | Yes |  |
| Profil › Keamanan akun: connect Google, create password, unlink | Yes |  |
| Sign in again before sensitive actions | Yes |  |
| Backoffice: Akun pengguna screen | Yes |  |
| Sign in with Apple |  | With the iOS app (App Store guideline 4.8) |
| Google One Tap on the web / backoffice SSO |  | Not planned |
| Phone OTP |  | Not used |

## Functional requirements

**R1 — Login screen** ([board](https://claude.ai/artifact/8BTpA9DGeXr8UJyzKTPtRX#artboard-LgMasuk))

1. R1.1 "Lanjutkan dengan Google" sits above the email form, separated by "atau masuk dengan email". The button uses Google's official branding.
2. R1.2 While connecting, the button shows a spinner and "Menghubungkan ke Google…", and can't be tapped twice.
3. R1.3 If the parent cancels the account picker, the app returns to the login screen with no error. On a network or Google error, it shows "Masuk dengan Google belum berhasil…" and the email form stays usable.
4. R1.4 The Daftar screen also offers "Daftar dengan Google" at the top.

**R2 — What happens after Google sign-in**

1. R2.1 The account is identified by its stable Google account ID, not by email.
2. R2.2 A Google account that is already linked logs straight in and goes to Beranda.
3. R2.3 If the Google email matches an existing account whose email is verified, Google is linked to it automatically. The parent sees the [linked notice](https://claude.ai/artifact/8BTpA9DGeXr8UJyzKTPtRX#artboard-LgTerhubung) once and an email confirms the link.
4. R2.4 If the matching account's email is **not** verified (accounts from before verification existed), the app does not link automatically. It asks for that account's password once, then links.
5. R2.5 A Google account whose email Google has not verified is rejected.
6. R2.6 Anything else is a new user and goes to Lengkapi profil (R3).

**R3 — Lengkapi profil** ([board](https://claude.ai/artifact/8BTpA9DGeXr8UJyzKTPtRX#artboard-LgLengkapi))

1. R3.1 Shows the Google account (name, email, "Google" badge) with a "Ganti" link to pick another account.
2. R3.2 Full name is pre-filled from Google and editable.
3. R3.3 The child section works like Tambah anak: Sudah lahir (name, birth date, gender) or Sedang hamil (optional name, due date, gender including "Belum tahu").
4. R3.4 The T&C checkbox reads "Saya orang tua/wali \[nama anak\] dan setuju dengan Syarat & Ketentuan serta Kebijakan Privasi arunika, termasuk pemrosesan data anak saya." The CTA stays disabled until it is ticked.
5. R3.5 "Mulai pakai arunika" creates the user, the family (with the user as Pemilik) and the first child in one step, then opens Beranda.
6. R3.6 Nothing is saved before R3.5. A parent who leaves and comes back within 15 minutes sees the form again. After that, they sign in with Google again and start the form fresh.
7. R3.7 Parents who arrive through an invite link skip the child section. They join the inviting family with the invited role, but still tick T&C.

**R4 — Email sign-up changes** ([board](https://claude.ai/artifact/8BTpA9DGeXr8UJyzKTPtRX#artboard-LgDaftar))

1. R4.1 The address field is removed. Address is asked at checkout (Keranjang Belanja) and for printed products.
2. R4.2 The same T&C wording as R3.4 is used. Email verification stays as it is today.

**R5 — Lupa password** ([board](https://claude.ai/artifact/8BTpA9DGeXr8UJyzKTPtRX#artboard-LgLupa))

1. R5.1 The screen always says "Cek email kamu", whether or not the email is registered and whatever the account type.
2. R5.2 Email + password accounts get the usual reset link. Google-only accounts get an email explaining how to sign in with Google, and how to create a password afterwards if they want one. Unknown emails get nothing.
3. R5.3 The screen also shows a "Lanjutkan dengan Google" shortcut.

**R6 — Profil › Keamanan akun** ([board](https://claude.ai/artifact/8BTpA9DGeXr8UJyzKTPtRX#artboard-LgKeamanan))

1. R6.1 Lists the two sign-in methods with their status: Email & password (Ubah / Buat password) and Google (Hubungkan / Lepas).
2. R6.2 "Hubungkan" links a Google account. That Google account must not already be linked to another arunika user.
3. R6.3 "Buat password" lets a Google-only user add email + password, using their Google email.
4. R6.4 The last remaining method can't be removed. "Lepas" is disabled with a note explaining why.
5. R6.5 Every link and unlink sends an email to the account's address.

**R7 — Sign in again before sensitive actions** ([board](https://claude.ai/artifact/8BTpA9DGeXr8UJyzKTPtRX#artboard-LgKonfirmasi))

1. R7.1 Deleting the account, unlinking a method and transferring Pemilik all need a fresh sign-in, done within the last 5 minutes.
2. R7.2 Google users sign in with Google again and must pick the same account. Password users enter their password.

**R8 — Sessions**

1. R8.1 A Google login creates the same arunika session as an email login. The Google token is not kept on the phone or the server after verification.
2. R8.2 Logging out also signs the app out of Google, so the account picker shows again next time.

## Monetization

There is no direct revenue. Google login is free for every user. The expected gain is more completed sign-ups feeding the Akses Premium funnel. Premium entitlement belongs to the family, so how a parent logs in doesn't change it.

## Child safety and privacy

- **Consent comes from the parent, explicitly.** Signing in with Google is not consent to process a child's data under UU PDP. The T&C checkbox in R3.4 is. Store the T&C version, the privacy policy version, when it was ticked, and where (Lengkapi profil or Daftar email).
- **Only basic data from Google:** the scopes `openid`, `email` and `profile`. arunika keeps the Google account ID, email and name. The profile photo is shown during sign-up but not stored. Momen Tumbuh asks for Drive access later, only when the parent turns on backup.
- **Children never log in.** No Google or email login appears inside Mode Anak or on child devices.
- **No way to probe which emails are registered.** Lupa password and email sign-up never say whether an email exists (R5.1). Rate-limit the Google endpoint like the email login.
- **Linking is safe because emails are verified.** Automatic linking (R2.3) needs a verified email on both sides, so nobody can take over an account by registering someone else's email first.
- **Deleting the account** removes the Google link along with the account. The parent can also revoke arunika in their Google account settings, and the next Google login then counts as a fresh consent.

## Backoffice

A new **Akun pengguna** page goes under Keluarga dan akun ([board](https://claude.ai/artifact/8BTpA9DGeXr8UJyzKTPtRX#artboard-BOLgAkun)). It lets support answer "I can't log in" without seeing any secrets.

- **B1** Search by email, user ID or family ID.
- **B2** Sign-in methods table: method, identity (email, masked Google ID), when added and how (sign-up, connected in the app, linked automatically), last used.
- **B3** Actions: "Kirim reset password" for password accounts. "Lepas tautan" for Google requires a written reason, is recorded in the history, and emails the user. The last method can't be removed.
- **B4** Consent card: T&C and privacy policy versions with the time each was accepted, the child-data consent, and the channel it came from.
- **B5** Sign-in history (kept 90 days): time, method, device, and result (success, cancelled, wrong password, rejected token).
- **B6** Backoffice never shows or changes passwords and never stores Google tokens.
- **B7** The family page's member list shows each member's sign-in method ("Masuk dengan" column, already in the Keluarga design).

## Metrics, release, risks and open questions

**Metrics** (targets are proposals; set them after 2 weeks of baseline)

| Metric | Definition | Target |
| --- | --- | --- |
| Sign-up completion | Families created ÷ visitors who open Daftar or tap the Google button | +\[x\] points vs. today |
| Google share | New families created via Google ÷ all new families | Watch, no target |
| Lengkapi profil completion | Families created ÷ new Google users who reach the screen | ≥ \[x\]% |
| Time to family | Median from the Google tap to Beranda | < 60 s |
| Google login failures | Rejected or errored Google sign-ins ÷ attempts (excluding cancels) | < 1% |
| Login support tickets | Tickets tagged login per 1,000 active families | Down vs. today |

**Release**

1. Backend first: identity table, Google endpoint, nullable passwords, and auto-link behind a flag. Address becomes optional server-side.
2. Internal testing track: debug, upload and Play App Signing keys all verified.
3. Staged Play rollout of the app (10% → 50% → 100%), with the Google button behind a remote flag.
4. Remove the address field from email sign-up in the same app release.

**Risks**

- **Google login works in testing but fails in the Play Store build** because the Play App Signing SHA-1 isn't registered. Check it on the internal track before rollout.
- **Duplicate accounts**, when a parent signs in with a different Google email than their email account. Mitigation: Keamanan akun › Hubungkan, plus a backoffice merge later if tickets show demand.
- **Old accounts without a verified email** can't auto-link (R2.4). Measure how many there are before launch.
- **Wording risk on consent:** the T&C text must be approved by legal before release.

**Open questions**

- Should parents who skip the child step (invited adults) see a softer T&C version?
- Does checkout need the address to be mandatory for physical products only, or for all purchases?
- When iOS ships, should Apple sign-in arrive in the same release as Google on iOS? (Required by Apple.)
