# Status

## feat/backoffice-roles (plan: arunika_app `openspec/changes/update-backoffice-roles`)

Done:
- V71 migration: publisher -> admin, editor -> reviewer, new CHECK, default `reviewer`.
- Roles `admin`, `approver`, `reviewer`; publish/hide/reorder/rollback routes need approver or admin.
- `POST /admin/admins` (admin only, approver or reviewer, default password), `DELETE /admin/admins/:id` (soft delete, revokes refresh tokens), `PATCH /admin/admins/:id/role` (admin only), last-admin guard, audit log entries.
- `openapi.yaml` updated.

Run: `go build ./...`, `go vet ./...`, `go test ./... -count=1` (the DB tests ran against a local PostgreSQL 16, because Docker is not available in the cloud session).

NOT run: `golangci-lint` (not installed here), `make test-e2e` (needs Docker).

Before deploy:
- Set `ADMIN_DEFAULT_PASSWORD` in the server `.env`. Without it, `POST /admin/admins` answers 503 `DEFAULT_PASSWORD_MISSING`.
- Created users are NOT forced to change the default password at first login (recommended follow-up).
- The backoffice change must ship with this one: the old backoffice sends `editor`/`publisher` roles.

## feat/tanya-alam (plan: arunika_app `openspec/changes/add-tanya-alam`), built in slices

Slice 1 (this PR so far): data and access.
- Legacy badges removed (tables, `GET /badges`, `/admin/content/badges`, tracing and counting awards); new `badges` + `child_badges` with `BadgeService.Evaluate` (rule types `nature_group_count`, `nature_card_finds`), seeded with 4 badges.
- `V72__tanya_alam_and_badges.sql`: species library, versions, look-alikes, group templates (seeded), settings (seeded), calibrations, template counters, identifications, quota, journal, missions (seeded), card finds, consent CHECK widened, `tanya_alam` flag (off).
- Access: Tanya Alam is part of Akses Premium. `TanyaAlamAccess.Check` = active subscription, then current `TANYA_ALAM` terms. The terms are NOT in `CurrentConsentVersions`, so no existing user is asked to consent again.
- `storage.ObjectStore`: `PresignPut` (R2), `Get`, `Delete`, `Copy` with key validation; local driver has no presign.
- Test harness: `TEST_POSTGRES_DSN` runs the DB tests against an existing server (no Docker needed).

Not built yet: recognition (`nature/` package, Pl@ntNet and BioCLIP adapters, `nature-clip` service), the app API routes, workers, backoffice API.

Run: `go build`, `go vet`, `go test ./...` twice, against a local PostgreSQL 16.
NOT run: `golangci-lint`, `make test-e2e`, anything against the real Pl@ntNet or R2.

## Tanya Alam — slice 2: recognition core (`nature/`)

Done, with unit tests (`go test ./nature`) and a DB-backed test (`tests/api/nature_store_test.go`):
- Provider interface, Pl@ntNet adapter (daily guard 450, 404 = no species), router with one fallback inside a 5 s budget.
- Calibration curves, confidence bands, safety rules (strictest wins; snakes, spiders, mushrooms, wasps/bees never "ok"; look-alikes raise the level; on-device hint labels set a floor even with no provider).
- `Engine.Identify`: answers only from reviewed library versions or group templates; provider text and scores never reach the answer; stale clips are not played; provider failure gives a template answer and `ProviderFailed` (for quota refund).
- `DBStore`: library lookups, live-only content, templates, settings, calibration.

Not done yet: HTTP endpoints, quota/Redis caps, journal/missions, workers, the BioCLIP service and its Go adapter (nothing calls the engine yet; flag `tanya_alam` stays off). Not run: Pl@ntNet against the real API (no key), BioCLIP at all.

## Tanya Alam — slice 3: app API, journal, workers

Done, covered by `tests/api/nature_*_test.go` (real Postgres) and the contract tests:
- `/children/:childId/nature/*`: config, consent, refused, uploads (+ `uploads/data` for drivers that cannot presign), identify, pick, wrong, journal (POST idempotent on `client_id`, GET), mission claim. 402 `PURCHASE_REQUIRED`, 403 `CONSENT_REQUIRED`, 429 `DAILY_LIMIT` / `RATE_LIMITED`, 503 `PAUSED`. Config, consent and refused need no purchase.
- Daily quota per child (Asia/Jakarta day): reserved in its own short transaction before the provider call, refunded when every provider fails. Test: 10 parallel calls at limit 3 serve exactly 3.
- Abuse caps (Redis; in-memory without Redis): `device_cap` per account and per `X-Device-Id` per day.
- Journal save in one transaction: entry upsert, level, badges (re-evaluated after a card find), weekly missions (3 per child per week, stable), Kartu Koleksi "Penemu" find.
- Photos: deleted when the answer is sent; kept for a retry only when every provider failed; `nature_uploads` (V73) lets the 15-minute purge job delete anything older than 24 h, even after the account is gone. Candidate lists reduced after 90 days. Daily cost alert emails admins once per day.
- Pl@ntNet is registered only when `PLANTNET_API_KEY` is set; with no key plant photos get the plant group template.

Decisions to know:
- `card_match` has the card id, title, `owned`, `new_find` and no price. It has no "related Discovery": there is no Discovery table to link to. Access needs Akses Premium, which unlocks every card, so `owned` is true for anyone who reaches it.
- A pick can never lower the safety level of the answer the child first saw.
- `candidates` in `nature_identifications` is now `{"candidates":[...],"offered":[species ids]}` and is cleared to `[]` after 90 days. Backoffice quality queries (section 5) must read that shape.

Not run / not done:
- No real Pl@ntNet call (no API key yet). BioCLIP (`nature-clip` service and Go adapter) is not built, so animals and insects get group templates until it is.
- No server-side face detector (`require_server_face_check` stays off; turning it on without one pauses identify, by design).
- Add an R2 lifecycle rule on `nature/tmp/` as a backstop; the app-level purge only works while the API is running.
- Backoffice API (section 5), backoffice UI (6) and the Flutter app (7) are not started.

## Tanya Alam, slice 4: backoffice API, BioCLIP service (2026-12-03)

Backoffice API (`/admin/nature/*`), 28 routes, all documented in `openapi.yaml`:

- Species library and review. Every save is a new immutable version; the served
  version changes only when an approver approves the submitted one, so a live
  species keeps answering children while an edit waits. Reviewers write and
  submit; approvers approve or return. A change that could make a live species
  less safe (lower level, un-flagging never-safe, changing group, removing a
  look-alike) needs an approver. Never-safe groups keep floors set in code.
  Approval is refused for incomplete content or for clips whose text changed
  after the recording (stale) or that have no recording.
- Look-alikes (symmetric), AR card link, group templates (approver).
- Writing queue from the template counters, never-safe groups first, and
  "Kurasi", which creates a draft starting from the group's template safety.
- Quality and cost: bands, sources, safety, per provider with p50/p90 latency
  and cost, per group, per day, the species children keep correcting, and the
  stale-clip list.
- Settings, with a validator per key. Unknown keys are refused, and so is
  anything that loosens safety.
- Missions and badges. A new badge starts inactive; an approver turns it on;
  the rule of an active badge is fixed.
- Evaluation runs (admin): a CSV of `image_url,label,never_safe`, one engine
  per provider with routes overridden, metrics including dangerous missed and
  expected calibration error, compared with the previous run. An isotonic (PAV)
  curve is fitted per run; applying it is refused for a run that missed
  anything dangerous.

Recognition:

- `nature/bioclip.go`: the adapter for `nature-clip`. It sends the photo and the
  label-set version, pushes the set when the service does not have it, and maps
  the keys it gets back onto the lineage it sent.
- `nature/labels.go`: the label set built from the live library (cached, with a
  version that changes when a species goes live or comes down), plus the group
  prompts, so an unwritten taxon lands on its group template.
- `services/nature-clip/`: the Python service (FastAPI + onnxruntime), the ONNX
  int8 export script with pinned revisions, the Dockerfile and its tests. It
  answers keys and scores only, keeps no photo and writes no file.
- `docker-compose.yml`: `nature-clip` with `mem_limit: 2g`, `cpus: 1.5`, no
  published port, and one photo at a time. The API depends on it being started,
  not healthy, so a model that fails to load cannot keep the API down.

Run: `go build ./...`, `gofmt`, `go test ./...` (handlers, nature, routes,
services, storage, api, contract, db, security) all pass against local
PostgreSQL 16, and `pytest` in `services/nature-clip` (7 tests) passes.

Not run: nothing has been deployed; the ONNX export has not been run (it needs
PyTorch and the model weights, so it belongs on a build machine); no real
BioCLIP or Pl@ntNet call has been made (`PLANTNET_API_KEY` and
`NATURE_CLIP_URL` are unset here, and without them neither adapter is wired);
the compose file has not been brought up, so the container limits and the
health check are unverified; no evaluation set exists yet, so accuracy, RAM and
p90 latency on the VPS (task 8.1) are still unmeasured.
