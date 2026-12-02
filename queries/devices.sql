-- name: AddDeviceReport :exec
-- Each report clears the ones past 90 days, so they never outlive what the privacy page promises.
WITH expired AS (DELETE FROM device_reports WHERE created_at < now() - interval '90 days')
INSERT INTO device_reports (report) VALUES (@report::jsonb);
