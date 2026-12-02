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
