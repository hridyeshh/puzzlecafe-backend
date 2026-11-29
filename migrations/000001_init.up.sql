-- puzzlecafe accounts: users, their sessions, emailed sign-in links, and daily puzzle results.

CREATE TABLE users (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    -- The account is the email: Google (a verified email) and the emailed link both sign in to it.
    email      TEXT NOT NULL UNIQUE CHECK (email = lower(email) AND char_length(email) <= 254),
    name       TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One row per signed-in browser. The cookie holds the token; only its SHA-256 is kept.
CREATE TABLE sessions (
    token_hash TEXT PRIMARY KEY,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Emailed links: single use, 15 minutes. By email, not user: the first link makes the account.
CREATE TABLE email_links (
    token_hash TEXT PRIMARY KEY,
    email      TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at    TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX email_links_email_idx ON email_links (email, created_at);

-- One summary per daily puzzle per day, in the shape of the browser's log (src/progress.ts). day is the player's local
-- date. Puzzles are never stored: they come from the date.
CREATE TABLE results (
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    day        DATE NOT NULL,
    game       TEXT NOT NULL CHECK (game ~ '^[a-z0-9-]{1,32}$'),
    seconds    INTEGER NOT NULL CHECK (seconds BETWEEN 0 AND 604800),
    done       BOOLEAN NOT NULL DEFAULT false,
    level      TEXT NOT NULL DEFAULT '' CHECK (level ~ '^[a-z0-9-]{0,16}$'),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, day, game)
);
