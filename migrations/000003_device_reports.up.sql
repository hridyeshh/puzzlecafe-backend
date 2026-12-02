-- The drive's anonymous performance reports (internal/devices): which GPU and machine, and how smoothly it ran. No
-- user and no address, kept 90 days (public/privacy.html on the site says so). The latest:
--   SELECT created_at, report->>'gpu', report->>'browser', report->>'fps', report->>'f95', report->>'knobs'
--   FROM device_reports ORDER BY id DESC LIMIT 50;
CREATE TABLE device_reports (
    id         BIGSERIAL   PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    report     JSONB       NOT NULL CHECK (octet_length(report::text) <= 4096)
);
CREATE INDEX device_reports_created_at ON device_reports (created_at);
