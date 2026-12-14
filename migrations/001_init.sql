CREATE TABLE IF NOT EXISTS schema_migrations (
    version INTEGER PRIMARY KEY
);

CREATE TABLE IF NOT EXISTS instruments (
    exchange   TEXT NOT NULL,
    symbol     TEXT NOT NULL,
    name       TEXT NOT NULL,
    meta       JSONB NOT NULL DEFAULT '{}',
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (exchange, symbol)
);

CREATE TABLE IF NOT EXISTS quotes_latest (
    exchange   TEXT NOT NULL,
    symbol     TEXT NOT NULL,
    last       DOUBLE PRECISION,
    bid        DOUBLE PRECISION,
    ask        DOUBLE PRECISION,
    bid_qty    DOUBLE PRECISION,
    ask_qty    DOUBLE PRECISION,
    last_qty   DOUBLE PRECISION,
    change     DOUBLE PRECISION,
    pct_change DOUBLE PRECISION,
    volume     DOUBLE PRECISION,
    high       DOUBLE PRECISION,
    low        DOUBLE PRECISION,
    open       DOUBLE PRECISION,
    close      DOUBLE PRECISION,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (exchange, symbol)
);

CREATE TABLE IF NOT EXISTS bars (
    exchange TEXT NOT NULL,
    symbol   TEXT NOT NULL,
    interval TEXT NOT NULL,
    bucket   TIMESTAMPTZ NOT NULL,
    open     DOUBLE PRECISION NOT NULL,
    high     DOUBLE PRECISION NOT NULL,
    low      DOUBLE PRECISION NOT NULL,
    close    DOUBLE PRECISION NOT NULL,
    volume   DOUBLE PRECISION NOT NULL,
    PRIMARY KEY (exchange, symbol, interval, bucket)
);

CREATE TABLE IF NOT EXISTS trades (
    id        BIGSERIAL PRIMARY KEY,
    exchange  TEXT NOT NULL,
    symbol    TEXT NOT NULL,
    ts        TIMESTAMPTZ NOT NULL,
    price     DOUBLE PRECISION,
    size      DOUBLE PRECISION,
    side      TEXT,
    seq       BIGINT,
    feed_time TEXT
);

CREATE INDEX IF NOT EXISTS trades_symbol_ts ON trades (exchange, symbol, ts DESC);

CREATE TABLE IF NOT EXISTS books_latest (
    exchange   TEXT NOT NULL,
    symbol     TEXT NOT NULL,
    levels     JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (exchange, symbol)
);
