-- Each reader's genre for a day, kept the first time it is asked (by the site or the morning email), so their topic of
-- the day never changes that day: not when more of the day's topics get written, nor when they change their genres.
-- Written by queries/topics.sql KeepReaderTopic.
CREATE TABLE reader_topics (
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    day     DATE NOT NULL,
    genre   TEXT NOT NULL,
    PRIMARY KEY (user_id, day)
);
