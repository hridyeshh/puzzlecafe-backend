# puzzlecafe-backend

Plan, status and next steps: `../puzzlecafe/PLAN.md` (Phase 7) and
`../puzzlecafe/docs/superpowers/plans/2026-11-28-accounts-backend.md` (this repo is that plan's `backend/`). Read them
first.

- Go API mirroring `../stickynotes/stickynotes-backend`: chi, pgx + sqlc, embedded golang-migrate, slog,
  `types.WriteError`. Never copy stickynotes' env values.
- `make docker-up && make dev`, `make test`, `go vet ./...`, and `make sqlc` after editing `migrations/` or `queries/`.
- Every query on user data filters by the session's user_id; there is no row-level security.
- Logs never carry an email address or a token (the exceptions: the sign-in link and the morning email's notes link on
  localhost, without RESEND_API_KEY).
- `internal/topics` is Topic of the day: the job (`write.go`, run every 5 minutes from main), the topic API and settings
  (`topics.go`), the morning email (`email.go`) and the stickynotes connection (`stickynotes.go`, the other half in
  `../stickynotes/stickynotes-backend/internal/connections`). Only article text ever goes to Gemini.
- `make test` runs on its own database, `puzzlecafe_test` in the same container (made on first run); the dev one's
  topics stay.
