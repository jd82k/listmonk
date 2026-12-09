package migrations

import (
	"log"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

func V7_0_0(db *sqlx.DB, fs stuffbin.FileSystem, ko *koanf.Koanf, lo *log.Logger) error {
	lo.Println("IMPORTANT: this upgrade might take a while if you have a large database. Please be patient ...")

	// E-mails are stored lowercased now, and looked up lowercased (test
	// messages, bounces, subscribing again, password resets), but older
	// versions kept them as entered: an address with a capital letter was not
	// found. Lowercase them.
	// The unique index on LOWER(email) leaves no two the same; the check keeps
	// it safe where that index is missing.
	if _, err := db.Exec(`
        UPDATE subscribers s SET email = LOWER(s.email)
        WHERE s.email <> LOWER(s.email)
            AND NOT EXISTS (SELECT 1 FROM subscribers o WHERE o.email = LOWER(s.email));

        -- Users' e-mails too (password resets, OIDC log-ins). Their table has no
        -- index on LOWER(email): leave any that would clash with another user.
        UPDATE users u SET email = LOWER(u.email)
        WHERE u.email <> LOWER(u.email)
            AND NOT EXISTS (SELECT 1 FROM users o WHERE o.id <> u.id AND LOWER(o.email) = LOWER(u.email));
	`); err != nil {
		return err
	}

	// Preserve users when their list role is deleted.
	if _, err := db.Exec(`
        ALTER TABLE users
            DROP CONSTRAINT IF EXISTS users_list_role_id_fkey,
            ADD CONSTRAINT users_list_role_id_fkey
                FOREIGN KEY (list_role_id) REFERENCES roles(id) ON DELETE SET NULL;
	`); err != nil {
		return err
	}

	// Settings.
	if _, err := db.Exec(`
        -- Migrate existing from_email to from_email[].
        UPDATE settings SET value = JSONB_BUILD_ARRAY(value)
        WHERE key = 'app.from_email' AND JSONB_TYPEOF(value) = 'string';

        -- Bounce providers and mailboxes are set on each SMTP server and
        -- messenger: the global ones are gone.
        DELETE FROM settings WHERE key IN ('bounce.ses_enabled', 'bounce.sendgrid_enabled', 'bounce.sendgrid_key',
            'bounce.ses', 'bounce.azure', 'bounce.sendgrid', 'bounce.postmark', 'bounce.forwardemail',
            'bounce.lettermint', 'bounce.resend', 'bounce.mailboxes');

        -- The SMTP server or messenger a bounce came back for.
        ALTER TABLE bounces ADD COLUMN IF NOT EXISTS channel TEXT NOT NULL DEFAULT '';

        -- Consolidate upload settings from many individualkeys into maps.
        INSERT INTO settings (key, value)
        SELECT 'upload.filesystem', '{"upload_path": "uploads", "upload_uri": "/uploads"}'::JSONB ||
            COALESCE(JSONB_OBJECT_AGG(SUBSTR(key, 19), value), '{}'::JSONB)
        FROM settings WHERE key LIKE 'upload.filesystem.%'
        ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value || settings.value;

        DELETE FROM settings WHERE key LIKE 'upload.filesystem.%';

        INSERT INTO settings (key, value)
        SELECT 'upload.s3', '{"url": "https://ap-south-1.s3.amazonaws.com", "public_url": "", "aws_access_key_id": "", "aws_secret_access_key": "", "aws_default_region": "ap-south-1", "bucket": "", "bucket_domain": "", "bucket_path": "/", "bucket_type": "public", "expiry": "167h"}'::JSONB ||
            COALESCE(JSONB_OBJECT_AGG(SUBSTR(key, 11), value), '{}'::JSONB)
        FROM settings WHERE key LIKE 'upload.s3.%'
        ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value || settings.value;

        DELETE FROM settings WHERE key LIKE 'upload.s3.%';

        -- Maximum upload size in KB. Preserve existing values.
        INSERT INTO settings (key, value) VALUES ('upload.max_file_size', '25000')
        ON CONFLICT (key) DO NOTHING;

        -- Login session duration.
        INSERT INTO settings (key, value) VALUES ('security.session_duration', '"7d"')
        ON CONFLICT (key) DO NOTHING;

        -- Signed links.
        INSERT INTO settings (key, value) VALUES ('security.signed_links', '{"enabled": false, "ttl": "120d"}')
        ON CONFLICT (key) DO NOTHING;

        -- Internal secret key for signing links.
        INSERT INTO settings (key, value)
        VALUES ('internal.secret_key', TO_JSONB(ENCODE(GEN_RANDOM_BYTES(32), 'hex')))
        ON CONFLICT (key) DO NOTHING;

        -- Preserve the existing OIDC redirect URL.
        UPDATE settings SET value = JSONB_SET(value, '{redirect_url}', (
            SELECT TO_JSONB(RTRIM(value#>>'{}', '/') || '/auth/oidc')
            FROM settings WHERE key = 'app.root_url'
        ))
        WHERE key = 'security.oidc' AND NOT (value ? 'redirect_url');

        -- OIDC RP-initiated logout option.
        UPDATE settings SET value = JSONB_SET(value, '{logout}', 'false'::JSONB)
        WHERE key = 'security.oidc' AND NOT (value ? 'logout');

        -- OIDC e-mail verification.
        UPDATE settings SET value = JSONB_SET(value, '{verify_email}', 'false'::JSONB)
        WHERE key = 'security.oidc' AND NOT (value ? 'verify_email');

        -- OIDC role sync on login.
        UPDATE settings SET value = JSONB_SET(value, '{auto_sync_roles}', 'false'::JSONB)
        WHERE key = 'security.oidc' AND NOT (value ? 'auto_sync_roles');

        -- OIDC claim mapping.
        UPDATE settings SET value = JSONB_SET(value, '{roles}', '[]'::JSONB)
        WHERE key = 'security.oidc' AND NOT (value ? 'roles');

        -- Enable the public subscription API.
        INSERT INTO settings (key, value) VALUES ('app.enable_public_subscription_api', 'false')
        ON CONFLICT (key) DO NOTHING;
	`); err != nil {
		return err
	}

	// Messages each SMTP server and messenger sent per minute, for its sending
	// limits. Earlier nightly builds kept SMTP servers' counts in smtp_usage.
	if _, err := db.Exec(`
        DO $$
        BEGIN
            IF to_regclass('smtp_usage') IS NOT NULL AND to_regclass('channel_usage') IS NULL THEN
                ALTER TABLE smtp_usage RENAME TO channel_usage;
                ALTER TABLE channel_usage RENAME COLUMN server TO channel;
                ALTER INDEX IF EXISTS idx_smtp_usage_minute RENAME TO idx_channel_usage_minute;
                IF EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'smtp_usage_pkey') THEN
                    ALTER TABLE channel_usage RENAME CONSTRAINT smtp_usage_pkey TO channel_usage_pkey;
                END IF;
            END IF;
        END $$;
        DROP TABLE IF EXISTS smtp_usage;
        CREATE TABLE IF NOT EXISTS channel_usage (
            channel    TEXT NOT NULL,
            minute     TIMESTAMP WITH TIME ZONE NOT NULL,
            count      INT NOT NULL DEFAULT 0,
            PRIMARY KEY (channel, minute)
        );
        CREATE INDEX IF NOT EXISTS idx_channel_usage_minute ON channel_usage(minute);
	`); err != nil {
		return err
	}

	// The global message rate and sliding window are gone: SMTP servers and
	// messengers have their own sending limits.
	if _, err := db.Exec(`
        DELETE FROM settings WHERE key IN ('app.message_rate', 'app.message_sliding_window',
            'app.message_sliding_window_duration', 'app.message_sliding_window_rate');
	`); err != nil {
		return err
	}

	// Sending groups of SMTP servers and messengers, in place of the default
	// "email" messenger.
	if err := addSendingGroups(db); err != nil {
		return err
	}

	// Media tags field.
	if _, err := db.Exec(`
        ALTER TABLE media ADD COLUMN IF NOT EXISTS tags TEXT[] NOT NULL DEFAULT '{}';
        CREATE INDEX IF NOT EXISTS idx_media_tags ON media USING GIN(tags);
	`); err != nil {
		return err
	}

	// List analytics.
	if _, err := db.Exec(`
CREATE INDEX IF NOT EXISTS idx_sub_lists_created_at ON subscriber_lists(created_at);
CREATE INDEX IF NOT EXISTS idx_sub_lists_unsubscribed_updated_at ON subscriber_lists(updated_at) WHERE status = 'unsubscribed';

DROP MATERIALIZED VIEW IF EXISTS mat_list_charts;
CREATE MATERIALIZED VIEW mat_list_charts AS
    WITH views AS (
        SELECT campaign_id, DATE_TRUNC('week', created_at)::DATE AS date, COUNT(*) AS count
        FROM campaign_views
        WHERE created_at >= CURRENT_DATE - INTERVAL '3 months' AND created_at <= NOW()
        GROUP BY campaign_id, date
    ), counts AS (
        SELECT list_id, DATE_TRUNC('week', created_at)::DATE AS date,
               COUNT(*) AS subscriptions, 0::BIGINT AS unsubscriptions, 0::BIGINT AS campaign_views
        FROM subscriber_lists
        WHERE created_at >= CURRENT_DATE - INTERVAL '3 months' AND created_at <= NOW()
        GROUP BY list_id, date
        UNION ALL
        SELECT list_id, DATE_TRUNC('week', updated_at)::DATE AS date,
               0::BIGINT, COUNT(*), 0::BIGINT
        FROM subscriber_lists
        WHERE status = 'unsubscribed'
            AND updated_at >= CURRENT_DATE - INTERVAL '3 months' AND updated_at <= NOW()
        GROUP BY list_id, date
        UNION ALL
        SELECT cl.list_id, v.date, 0::BIGINT, 0::BIGINT, SUM(v.count)::BIGINT
        FROM views v JOIN campaign_lists cl ON cl.campaign_id = v.campaign_id
        WHERE cl.list_id IS NOT NULL
        GROUP BY cl.list_id, v.date
    )
    SELECT list_id, date, SUM(subscriptions)::BIGINT AS subscriptions,
           SUM(unsubscriptions)::BIGINT AS unsubscriptions,
           SUM(campaign_views)::BIGINT AS campaign_views
    FROM counts
    GROUP BY list_id, date;
CREATE UNIQUE INDEX IF NOT EXISTS mat_list_charts_idx ON mat_list_charts (list_id, date);
	`); err != nil {
		return err
	}

	return nil
}
