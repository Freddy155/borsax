ALTER TABLE instruments ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'equity';

CREATE TABLE IF NOT EXISTS alert_rules (
    id                BIGSERIAL PRIMARY KEY,
    exchange          TEXT NOT NULL,
    symbol            TEXT NOT NULL,
    kind              TEXT NOT NULL,
    threshold         DOUBLE PRECISION NOT NULL,
    email             TEXT NOT NULL,
    cooldown_seconds  INTEGER NOT NULL,
    last_sent         TIMESTAMPTZ,
    enabled           BOOLEAN NOT NULL DEFAULT TRUE
);
