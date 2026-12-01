DROP TABLE topics;
ALTER TABLE users
    DROP COLUMN genres, DROP COLUMN time_zone, DROP COLUMN morning_email, DROP COLUMN email_hour,
    DROP COLUMN emailed_on, DROP COLUMN stickynotes_grant;
