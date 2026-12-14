# BorsaX

Self-hosted market data in one store and one API, with room for more than one broker. The only broker wired up today is Mubasher Trade, for the Egyptian Exchange.

The server is headless. Postgres holds the data. One admin session creates API keys, and those keys read the feed over REST and WebSocket. There is no bundled UI.

The Mubasher Trade adapter uses one login and one Phoenix connection. It speaks the same wire protocol as MubasherTrade Pro Egypt. That login is the desktop client's session, so one of them gets kicked. This server is not a Mubasher or EGX product.

## Run

Docker (Postgres + server):

```bash
cp .env.example .env
# set MUBASHER_USERNAME and MUBASHER_PASSWORD
docker compose up --build
```

Compose creates a Postgres user, password, and database all named `borsax`, and it does not publish the database port. The API is on `127.0.0.1:8787`.

On a Linux server, install a systemd service:

```bash
sudo ./install.sh --system
```

User service (starts at login; on headless hosts prefer `--system` or `loginctl enable-linger`):

```bash
./install.sh
```

The installer writes `~/.config/borsax/borsax.env` (or `/etc/borsax.env` for `--system`) from `.env` if present, otherwise `.env.example`. Set `MUBASHER_USERNAME`, `MUBASHER_PASSWORD`, and `DATABASE_URL`. Postgres must be reachable separately. `./install.sh --uninstall` removes the service and binary and leaves the env file.

Logs: `journalctl -u borsax -f` (system) or `journalctl --user -u borsax -f` (user).

The API listens on `127.0.0.1:8080` by default. `GET /health` is open. The first start creates one admin from `ADMIN_USER` and `ADMIN_PASSWORD` (8 or more characters). Later changes to those variables are ignored until that row is deleted. `POST /login` `{username, password}` returns an admin session (7 days) for key management, mail, watchlists, and alerts. API keys are for the market feed only: read routes, pin and unpin, and `GET /ws`. WebSocket clients may pass `?token=`.

`MUBASHER_PRICE_PASSWORD` is the Phoenix field-21 password. The Pro client hardcodes six asterisks. Override the env var if price auth rejects that.

## What it stores

From Mubasher Trade:

- The CASE symbol master and the latest quote for every symbol, refreshed whenever the feed sends one.
- Today's daily bar for every symbol, taken from the quote's open, high, low, close/last, and volume. The session date is Africa/Cairo.
- Order book, time and sales, and 1-minute bars only for pinned symbols. Pin with `PUT /pins/COMI` or a WebSocket `subscribe`. Config `BORSAX_PINS` pins without a client. At most `MAX_DETAIL` symbols (default 20) get depth and trades at once.
- Trades older than 7 days and 1-minute bars older than 30 days are deleted. Daily bars are kept.

Quotes are served from memory. Postgres is updated every couple of seconds, so a restart still has the last quote.

## What it does not store

Older intraday bars. After the quote session is up, the process dials a content host when a later `SVR_INF` segment contains `host:port`, and asks for daily OHLC only for pinned symbols. No captured OHLC frame is in this repo, so `ParseOHLCFrame` does not invent bars. `GET /health` field `backfill` is `off` until a session starts, then `connected` or `unavailable: ...`. Today's daily bars still come from the live quote.

Order entry is out.

## API

`GET /docs` is a Scalar playground. `GET /openapi.yaml` is the spec. Both are public. Requests you send from the playground still need a bearer token or `?token=`. Agents that call the API should read `docs/agent-api.md`.

- `POST /login` `{username, password}` returns `{token, token_id, expires_at}`
- `GET /me` returns `{username}`
- `POST /tokens` `{name, expires_at?}` returns the secret once. `expires_at` is RFC3339 and optional.
- `GET /tokens` lists keys with `expires_at`, `last_used_at`, `request_count`, `ws_messages`, `bytes_in`, `bytes_out`
- `GET /tokens/{id}` adds `daily` rows (Africa/Cairo dates): requests, WebSocket messages, and bytes
- `PATCH /tokens/{id}` `{expires_at}` sets expiry. `null` clears it. A past time expires the key immediately.
- `DELETE /tokens/{id}` revokes the key and its usage history
- `GET /settings/mail`, `PUT /settings/mail` with `transport` of `off`, `smtp`, or `resend`. Secrets come back as `smtp_password_set` and `resend_api_key_set`. An empty secret on PUT keeps the saved one.
- `GET /watchlists`, `POST /watchlists`, `GET /watchlists/{id}`, `PUT /watchlists/{id}`, `DELETE /watchlists/{id}`. Body is `{name, symbols}`. A symbol is `COMI` or `CASE~COMI`.
- `GET /indices` returns `EGX30`, `EGX33`, `EGX70`, `EGX100` in that order
- `GET /health` includes `phoenix`, `symbols`, `last_quote`, `last_error`, `stale`, `backfill`
- `GET /instruments?q=&kind=index|equity`
- `GET /quotes?sort=pct_change|volume|symbol|change|price&dir=asc|desc&limit=&q=&kind=&min_price=&max_price=&min_change=&max_change=&min_pct=&max_pct=&min_volume=`
- `GET /quotes/{symbol}`
- `GET /bars/{symbol}?interval=1d|1m&from=&to=` (`from` and `to` are RFC3339)
- `GET /trades/{symbol}?limit=`
- `GET /books/{symbol}`
- `PUT /pins/{symbol}` and `DELETE /pins/{symbol}`
- `GET /alerts`, `POST /alerts`, `DELETE /alerts/{id}`
- `GET /portfolios`, `GET /portfolios/{account}/holdings`, `POST /portfolios/import`
- `POST /statements` with optional `{sec_acc_num}` freezes one account. `GET /statements` lists them. `GET /statements/{id}` returns the PDF.
- `GET /ws`

`stale` is true only inside the EGX window, Sunday–Thursday 10:00–14:30 Africa/Cairo, when Phoenix is down or the last quote is older than `STALE_AFTER` seconds (default 30). Outside that window a quiet feed is not stale. It is not an email.

`GET /indices` is the main index strip: `EGX30`, `EGX33`, `EGX70`, `EGX100`. `kind=index` on `/instruments` and `/quotes` also includes `EGX30CWI`, anything in `INDEX_SYMBOLS`, and master rows whose metadata marks them as an index.

Alert rules, portfolio import, and statements are admin-only. Alert kinds are `price_above`, `price_below`, `pct_above`, `pct_below`, `volume_above`. Volume uses the session total, so the rule fires when the day's volume crosses the threshold, then waits out `cooldown_seconds` (default `ALERT_COOLDOWN`, 15 minutes). `last_sent` is recorded after the mail send succeeds. A failed send is retried on the next quote. Mail uses the saved admin settings. Until those are saved, the process falls back to `MAIL_TRANSPORT` (`off`, `smtp`, or `resend`) and the `SMTP_*`, `RESEND_API_KEY`, and `MAIL_FROM` env vars. A full send queue drops the message and logs it.

A symbol is `COMI` or `CASE~COMI`. `POST /portfolios/import` uses the open price session and returns 503 when that session is down. One stored account can be omitted from `POST /statements`; more than one account requires `sec_acc_num`.

WebSocket: on connect, a snapshot of every quote. Then `quote` messages a few times a second. Send `{"action":"subscribe","symbol":"COMI","channels":["book","trades"]}` to pin that symbol and receive `book` and `trade` messages. `unsubscribe` drops the pin when no REST pin remains. `{"action":"ping"}` returns `{"type":"pong"}`. `{"action":"snapshot"}` sends the quote list again.

