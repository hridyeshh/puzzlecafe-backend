# puzzlecafe-backend

Plan, status and next steps: `../puzzlecafe/PLAN.md` (Phase 7) and
`../puzzlecafe/docs/superpowers/plans/2026-11-28-accounts-backend.md` (this repo is that plan's `backend/`). Read them
first.

- Go API mirroring `../stickynotes/stickynotes-backend`: chi, pgx + sqlc, embedded golang-migrate, slog,
  `types.WriteError`. Never copy stickynotes' env values.
- `make docker-up && make dev`, `make test`, `go vet ./...`, and `make sqlc` after editing `migrations/` or `queries/`.
- Every query on user data filters by the session's user_id; there is no row-level security.
- Logs never carry an email address or a token (the one exception: the sign-in link on localhost).
