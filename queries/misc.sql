-- name: get-dashboard-charts
SELECT data FROM mat_dashboard_charts;

-- name: get-dashboard-counts
SELECT data FROM mat_dashboard_counts;

-- name: get-settings
SELECT JSON_OBJECT_AGG(key, value) AS settings FROM (SELECT * FROM settings ORDER BY key) t;

-- name: update-settings
UPDATE settings AS s SET value = c.value
    -- For each key in the incoming JSON map, update the row with the key and its value.
    FROM(SELECT * FROM JSONB_EACH($1)) AS c(key, value) WHERE s.key = c.key;

-- name: update-settings-by-key
UPDATE settings SET value = $2, updated_at = NOW() WHERE key = $1;

-- name: get-db-info
SELECT JSON_BUILD_OBJECT('version', (SELECT VERSION()),
                        'size_mb', (SELECT ROUND(pg_database_size((SELECT CURRENT_DATABASE()))/(1024^2)))) AS info;

-- name: add-sending-renames
-- Records one save's renames of sending groups and channels ([{"old", "new"}]), which campaigns
-- follow at the next start, when the running app knows the new names.
INSERT INTO settings (key, value) VALUES ('sending.renames', JSONB_BUILD_ARRAY($1::JSONB))
    ON CONFLICT (key) DO UPDATE SET value = settings.value || JSONB_BUILD_ARRAY($1::JSONB), updated_at = NOW();

-- name: get-sending-renames
SELECT COALESCE((SELECT value FROM settings WHERE key = 'sending.renames'), '[]'::JSONB);

-- name: get-unfinished-campaign-messengers
SELECT name, messenger FROM campaigns WHERE status NOT IN ('finished', 'cancelled') ORDER BY id;

-- name: get-channel-usage
SELECT channel, minute, count FROM channel_usage WHERE channel = $1 AND minute >= $2 ORDER BY minute;

-- name: add-channel-usage
INSERT INTO channel_usage (channel, minute, count) VALUES ($1, $2, $3)
    ON CONFLICT (channel, minute) DO UPDATE SET count = channel_usage.count + EXCLUDED.count;

-- name: prune-channel-usage
DELETE FROM channel_usage WHERE minute < $1;
