-- name: TopicGenres :many
-- The genres with a topic to show on day.
SELECT genre FROM topics WHERE day = $1 AND NOT pulled ORDER BY genre;

-- name: GetTopic :one
SELECT content FROM topics WHERE day = $1 AND genre = $2 AND NOT pulled;

-- name: WrittenTopics :many
-- Which (day, genre) pairs exist from a day on, pulled ones too (they are never rewritten).
SELECT to_char(day, 'YYYY-MM-DD')::text AS day, genre FROM topics WHERE day >= $1;

-- name: UsedArticles :many
SELECT article FROM topics;

-- name: SaveTopic :exec
INSERT INTO topics (day, genre, article, content) VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING;

-- name: GetSettings :one
SELECT email, name, genres, time_zone, morning_email, email_hour, stickynotes_grant <> '' AS stickynotes
FROM users WHERE id = $1;

-- name: UpdateSettings :exec
-- A NULL leaves that setting as it is.
UPDATE users SET
    name          = coalesce(sqlc.narg(name)::text, name),
    genres        = coalesce(sqlc.narg(genres)::text[], genres),
    time_zone     = coalesce(sqlc.narg(time_zone)::text, time_zone),
    morning_email = coalesce(sqlc.narg(morning_email)::boolean, morning_email),
    email_hour    = coalesce(sqlc.narg(email_hour)::smallint, email_hour)
WHERE id = @id;

-- name: KnownTimeZone :one
SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_timezone_names WHERE name = $1);

-- name: ClaimMorningEmails :many
-- Readers whose morning email is due (their hour, or up to two hours late), marked sent for their local day in the
-- same statement, so two runs never both send one. A failed send hands the day back (ReleaseMorningEmail).
UPDATE users u SET emailed_on = (now() AT TIME ZONE u.time_zone)::date
WHERE u.id IN (
    SELECT id FROM users
    WHERE morning_email AND time_zone <> ''
      AND extract(hour FROM now() AT TIME ZONE time_zone) BETWEEN email_hour AND email_hour + 2
      AND (emailed_on IS NULL OR emailed_on < (now() AT TIME ZONE time_zone)::date)
    LIMIT 50
    FOR UPDATE SKIP LOCKED)
RETURNING u.id, u.email, u.genres, to_char(u.emailed_on, 'YYYY-MM-DD')::text AS day,
    ((u.emailed_on + 1)::timestamp AT TIME ZONE u.time_zone)::timestamptz AS day_ends;

-- name: ReleaseMorningEmail :exec
UPDATE users SET emailed_on = emailed_on - 1 WHERE id = $1;

-- name: Unsubscribe :exec
UPDATE users SET morning_email = false WHERE id = $1;

-- name: UserGenres :one
SELECT genres FROM users WHERE id = $1;

-- name: StickynotesGrant :one
SELECT stickynotes_grant FROM users WHERE id = $1;

-- name: SetStickynotesGrant :exec
UPDATE users SET stickynotes_grant = $2 WHERE id = $1;

-- name: DropStickynotesGrant :exec
-- Only the grant that failed: a newer one, from a reconnect meanwhile, stays.
UPDATE users SET stickynotes_grant = '' WHERE id = $1 AND stickynotes_grant = $2;

-- name: KeepReaderTopic :one
-- A reader's genre for day: the first one given stays all day while its topic is shown (a pulled one gives way to the
-- one given now). ponytail: a row per reader per day read, kept like results; clear the days over everywhere if the
-- table ever matters.
INSERT INTO reader_topics (user_id, day, genre) VALUES (@user_id, @day, @genre)
ON CONFLICT (user_id, day) DO UPDATE
    SET genre = CASE WHEN reader_topics.genre = ANY(@available::text[]) THEN reader_topics.genre ELSE EXCLUDED.genre END
RETURNING genre;
