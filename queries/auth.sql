-- name: UpsertUser :one
-- A name (from Google) fills an empty one and never overwrites it. created: the account was made just now (its
-- created_at is this transaction's now()), so the site goes on to onboarding.
INSERT INTO users (email, name) VALUES (@email, @name)
ON CONFLICT (email) DO UPDATE SET name = CASE WHEN users.name = '' THEN EXCLUDED.name ELSE users.name END
RETURNING id, email, name, created_at = now() AS created;

-- name: GetUser :one
SELECT * FROM users WHERE id = $1;

-- name: DeleteUser :exec
-- Sessions and results go by cascade; links are by email, so they go here.
WITH gone AS (DELETE FROM users WHERE id = $1 RETURNING email)
DELETE FROM email_links WHERE email IN (SELECT email FROM gone);

-- name: CreateSession :exec
-- Each sign-in clears every expired session first, so they don't pile up.
WITH expired AS (DELETE FROM sessions WHERE expires_at < now())
INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3);

-- name: SessionUser :one
SELECT user_id FROM sessions WHERE token_hash = $1 AND expires_at > now();

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = $1;

-- name: CreateEmailLink :exec
-- A link lives 15 minutes and counts toward the hourly caps for an hour; a day on, it goes, with the address it was
-- sent to (often someone with no account).
WITH old AS (DELETE FROM email_links WHERE created_at < now() - interval '1 day')
INSERT INTO email_links (token_hash, email, expires_at) VALUES ($1, $2, $3);

-- name: RecentEmailLinks :one
-- Links sent in the last hour: to this address, and to anyone. The second is the cap on mailing a list of strangers,
-- which the per-IP limit can't hold (X-Forwarded-For is the caller's to write on the Railway domain).
SELECT count(*) FILTER (WHERE email = $1) AS to_address, count(*) AS to_anyone
FROM email_links WHERE created_at > now() - interval '1 hour';

-- name: UseEmailLink :one
-- One statement, so two racing clicks can't both win.
UPDATE email_links SET used_at = now()
WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()
RETURNING email;
