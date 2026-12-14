CREATE TABLE IF NOT EXISTS admin (
    id            BIGSERIAL PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS admin_sessions (
    id         BIGSERIAL PRIMARY KEY,
    token_hash TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS api_keys (
    id            BIGSERIAL PRIMARY KEY,
    name          TEXT NOT NULL DEFAULT '',
    token_hash    TEXT NOT NULL UNIQUE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at    TIMESTAMPTZ,
    last_used_at  TIMESTAMPTZ,
    request_count BIGINT NOT NULL DEFAULT 0,
    ws_messages   BIGINT NOT NULL DEFAULT 0,
    bytes_in      BIGINT NOT NULL DEFAULT 0,
    bytes_out     BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS api_key_daily (
    api_key_id    BIGINT NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
    day           DATE NOT NULL,
    request_count BIGINT NOT NULL DEFAULT 0,
    ws_messages   BIGINT NOT NULL DEFAULT 0,
    bytes_in      BIGINT NOT NULL DEFAULT 0,
    bytes_out     BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (api_key_id, day)
);

ALTER TABLE watchlists DROP COLUMN IF EXISTS account_id;
DELETE FROM watchlists a
USING watchlists b
WHERE a.name = b.name AND a.id > b.id;
CREATE UNIQUE INDEX IF NOT EXISTS watchlists_name_key ON watchlists (name);

ALTER TABLE alert_rules DROP COLUMN IF EXISTS account_id;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = 'public' AND table_name = 'mail_settings' AND column_name = 'account_id'
    ) THEN
        CREATE TABLE mail_settings_v2 (
            id             SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
            transport      TEXT NOT NULL DEFAULT 'off',
            smtp_host      TEXT NOT NULL DEFAULT '',
            smtp_port      TEXT NOT NULL DEFAULT '587',
            smtp_user      TEXT NOT NULL DEFAULT '',
            smtp_password  TEXT NOT NULL DEFAULT '',
            resend_api_key TEXT NOT NULL DEFAULT '',
            mail_from      TEXT NOT NULL DEFAULT ''
        );
        INSERT INTO mail_settings_v2 (id, transport, smtp_host, smtp_port, smtp_user, smtp_password, resend_api_key, mail_from)
        SELECT 1, transport, smtp_host, smtp_port, smtp_user, smtp_password, resend_api_key, mail_from
        FROM mail_settings
        LIMIT 1;
        DROP TABLE mail_settings;
        ALTER TABLE mail_settings_v2 RENAME TO mail_settings;
    END IF;
END $$;

DROP TABLE IF EXISTS api_tokens;
DROP TABLE IF EXISTS accounts CASCADE;
