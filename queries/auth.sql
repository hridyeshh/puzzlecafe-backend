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
INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3);

-- name: SessionUser :one
SELECT user_id FROM sessions WHERE token_hash = $1 AND expires_at > now();

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = $1;

-- name: CreateEmailLink :exec
INSERT INTO email_links (token_hash, email, expires_at) VALUES ($1, $2, $3);

-- name: RecentEmailLinks :one
SELECT count(*) FROM email_links WHERE email = $1 AND created_at > now() - interval '1 hour';

-- name: UseEmailLink :one
-- One statement, so two racing clicks can't both win.
UPDATE email_links SET used_at = now()
WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()
RETURNING email;
