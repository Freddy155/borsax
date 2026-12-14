CREATE TABLE IF NOT EXISTS portfolios (
    sec_acc_num TEXT PRIMARY KEY,
    status      TEXT NOT NULL DEFAULT '',
    raw         JSONB NOT NULL DEFAULT '{}',
    imported_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS holdings (
    sec_acc_num TEXT NOT NULL REFERENCES portfolios (sec_acc_num) ON DELETE CASCADE,
    exchange    TEXT NOT NULL,
    symbol      TEXT NOT NULL,
    quantity    DOUBLE PRECISION NOT NULL,
    avg_cost    DOUBLE PRECISION NOT NULL,
    lot_size    INTEGER NOT NULL DEFAULT 1,
    description TEXT NOT NULL DEFAULT '',
    market_price DOUBLE PRECISION,
    PRIMARY KEY (sec_acc_num, exchange, symbol)
);

CREATE TABLE IF NOT EXISTS holding_statements (
    id          BIGSERIAL PRIMARY KEY,
    sec_acc_num TEXT NOT NULL,
    as_of       TIMESTAMPTZ NOT NULL,
    positions   JSONB NOT NULL,
    totals      JSONB NOT NULL
);
