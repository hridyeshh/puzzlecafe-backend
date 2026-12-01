-- Topic of the day (Phase 7.2) and the stickynotes connection (7.3).

ALTER TABLE users
    -- Genre ids the reader picked (internal/topics/genres.go); empty reads every genre in turn.
    ADD COLUMN genres            TEXT[]   NOT NULL DEFAULT '{}' CHECK (cardinality(genres) <= 16),
    -- An IANA name Postgres knows (checked against pg_timezone_names on write), from the browser; '' until sent.
    ADD COLUMN time_zone         TEXT     NOT NULL DEFAULT '',
    -- The morning email is opt-in; it goes at email_hour local time (or up to two hours later).
    ADD COLUMN morning_email     BOOLEAN  NOT NULL DEFAULT false,
    ADD COLUMN email_hour        SMALLINT NOT NULL DEFAULT 7 CHECK (email_hour BETWEEN 0 AND 23),
    -- The reader's local day of the last morning email: one a day.
    ADD COLUMN emailed_on        DATE,
    -- The grant stickynotes gave puzzlecafe to add this reader's notes; '' when not connected. Useless without
    -- STICKYNOTES_CLIENT_SECRET, which lives only in the environment.
    ADD COLUMN stickynotes_grant TEXT     NOT NULL DEFAULT '';

-- One topic per genre per day, the same for every reader of that genre. Written ahead by the daily job from one
-- Wikipedia article, never the same article twice. A pulled topic is never shown and never rewritten:
--   UPDATE topics SET pulled = true WHERE day = '2026-12-01' AND genre = 'space';
-- A corrected one is an UPDATE of content.
CREATE TABLE topics (
    day        DATE        NOT NULL,
    genre      TEXT        NOT NULL CHECK (genre ~ '^[a-z]{1,24}$'),
    article    TEXT        NOT NULL UNIQUE,
    content    JSONB       NOT NULL,
    pulled     BOOLEAN     NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (day, genre)
);
