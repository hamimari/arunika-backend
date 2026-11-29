# arunika-backend — instructions for AI assistants

Go 1.25 · Gin · GORM · PostgreSQL 15 · Redis 7 · Flyway · JWT. Part of the Arunika
product with `arunika_app` (Flutter) and `arunika-backoffice` (React admin).
Specs and change proposals live in `../arunika_app/openspec/` (OpenSpec). Read
`README.md` for the full tech stack; do not re-explore the tree to find conventions.

## Commands

```bash
make test-fast     # go test ./...  (inner loop; DB/API suites need Docker)
make test-all      # lint + build + -race + coverage ratchet (what a PR runs)
make fmt           # gofmt -w .
make build         # go build ./...
make coverage-baseline   # only after an intentional coverage change
```

`test-all` needs `gotestsum` v1.13.0 and `golangci-lint` v2.13.2. Without Docker,
run the unit suites only: `go test ./handlers/... ./services/... ./middlewares/... ./utils/... ./routes/...`.
CI (`.github/workflows/pr.yml`) runs everything with Docker, so a push is still
tested there. See `docs/automation-testing.md`.

## Layout and conventions

- `routes/` router setup · `handlers/` HTTP · `services/` business logic ·
  `models/` GORM structs · `registry/` dependency wiring · `middlewares/` JWT,
  admin auth, CORS · `templates/` email HTML · `tests/{db,api,contract,security,e2e}`.
- New endpoint = handler + service + route + a row in `openapi.yaml` (the contract
  test fails if routes and the spec drift) + tests at the matching level.
- Migrations: `db/migrations/V<next>__snake_case_description.sql`. Take the next number
  after the highest existing file (sort with `ls | sort -V`, not plain `ls`).
  Never edit an applied migration. Use `IF NOT EXISTS` like the existing ones.
- Test builders and fakes are in `tests/fixtures/` (`NewUser`, `FreshDB`, `FakePlay`).
  No test may need a real Google/Play credential.
- Every change must keep `gofmt -l .` clean and must not lower the coverage ratchet.

## Hard constraints (product)

- Children have no accounts. Parents consent. Never log or store child photos/faces.
- Store billing only (Google Play now). No web payments.
- UU PDP: consent must be provable (`user_consents`, append-only); account deletion
  must remove or anonymise personal data.

## Git

Branch from `master`, never push to `master`. Branch names: `feat/…`, `fix/…`,
`chore/…`. Commit messages are imperative and describe the why. Open a PR; do not
merge it.
