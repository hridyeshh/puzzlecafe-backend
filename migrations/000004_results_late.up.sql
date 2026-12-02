-- A result first played after its day (the archive): it fills that day's calendar square but never the streak. Once a
-- day was played on time it stays on time (queries/results.sql).
ALTER TABLE results ADD COLUMN late BOOLEAN NOT NULL DEFAULT false;
