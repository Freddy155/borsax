# BorsaX API for agents

BorsaX keeps broker data in one store and serves it from one API. These routes are the Mubasher Trade feed. A request has no broker field, and no second broker is connected.

Read this before calling the API, reading a response, or changing a route. Field names are also in `internal/api/openapi.yaml` (`GET /openapi.yaml`). `GET /docs` is the playground over that file.

The running Compose server is `http://127.0.0.1:8787`. A process started without Compose listens on `HTTP_ADDR`, default `127.0.0.1:8080`. Paths below are on that origin. JSON responses use `Content-Type: application/json`.

## Callers

Two secrets. They are not interchangeable.

- An **admin session** comes from `POST /login` with the BorsaX admin (`ADMIN_USER` / `ADMIN_PASSWORD`). It lasts 7 days. It can call every route.
- A **feed key** comes from `POST /tokens`. The secret is in that response only. A feed key can call market reads, pin and unpin, and `GET /ws`. Admin routes answer `403` `{"error":"admin token required"}`.

Send the secret as `Authorization: Bearer <secret>` or `?token=<secret>`. The scheme is case-insensitive. The header wins when both are set. WebSocket clients use the same secret on the upgrade request. A request body larger than 1 MiB fails on any route that reads it. `POST /login` answers `400` `{"error":"bad json"}`.

Public routes skip the secret: `GET /health`, `GET /docs`, `GET /openapi.yaml`, `POST /login`.

A missing or unknown secret is `401` `{"error":"unauthorized"}`. A database error while checking the secret is `503` `{"error":"unavailable"}`. Every error body is that one `error` string. `204` responses have an empty body.

The Mubasher Trade login is environment (`MUBASHER_USERNAME`, `MUBASHER_PASSWORD`), not a request. There is no route that logs into the broker.

## Reading a body

Prices are JSON numbers or `null`. A `null` price means the feed has not sent that field. Treat `null` as missing. `quotes`, `instruments`, `alerts`, `portfolios`, `statements`, `watchlists`, and `holdings` are `[]` when empty.

Times are RFC3339. A zero time is `0001-01-01T00:00:00Z` and means "not set".

A symbol in a path or body is `COMI` or `CASE~COMI`. A bare symbol uses the `EXCHANGE` config, default `CASE`. `CASE~COMI` is one path segment.

Quote objects use `description` for the company name. Instrument objects use `name`. Quote numbers that have not arrived are present and `null` (`last`, `bid`, `ask`, `bid_qty`, `ask_qty`, `last_qty`, `change`, `pct_change`, `volume`, `high`, `low`, `open`, `close`). `ts` is when the server applied the quote.

`GET /quotes` includes symbols known from the master even when no tick has arrived (null prices, zero `ts`). `GET /quotes/{symbol}` answers `404` `{"error":"not found"}` until a tick is stored for that symbol.

Amounts on holdings are Egyptian pounds.

## Health and the board

`GET /health` is public.

```json
{"ok":true,"phoenix":true,"symbols":319,"last_quote":"...","last_error":"","stale":false,"backfill":"unavailable: no content host"}
```

`ok` and `phoenix` are the same boolean: the price session is up. `symbols` is the larger of the master size and the live quote count. `last_error` is a short sentence, empty when the session is fine. `stale` is true only during the cash session, Sunday–Thursday 10:00–14:30 Africa/Cairo, when the session is down or the last quote is older than `STALE_AFTER` seconds (default 30). Outside that window `stale` is false. `backfill` is `off` before a session, then `connected` or `unavailable` with a short reason. Today's daily bars still come from quotes when backfill is unavailable.

`GET /indices` returns `{"indices":[...]}` with `EGX30`, `EGX33`, `EGX70`, `EGX100` in that order. A missing tick is a quote with null prices, not an omission.

## Market reads

Feed key or admin. Unknown symbol on a single-object route is `404` `{"error":"not found"}`. A bad symbol is `400` `{"error":"invalid symbol"}`. A store failure on bars or trades is `500` `{"error":"internal error"}`. A store failure on a book is `500` `{"error":"book lookup failed"}`.

`GET /instruments?q=&kind=` returns `{"instruments":[...]}`. `kind` is `equity` or `index`. A row with no kind is equity. `q` matches symbol or name. `kind=index` includes `EGX30CWI` and master rows marked as indexes, not only the four on `/indices`.

`GET /quotes` returns `{"quotes":[...]}`. Filters: `q`, `kind`, `min_price`, `max_price`, `min_change`, `max_change`, `min_pct`, `max_pct`, `min_volume`. A present filter that is not a number is `400` `{"error":"<name> must be a number"}`. `sort` is `pct_change` (default), `volume`, `symbol`, `change`, or `price`. Any other sort key sorts by `pct_change`. `dir=asc` is ascending; anything else is descending. `limit` defaults to 500. A missing or non-numeric limit stays at 500. A null number sorts after every quote that has a number, in both directions.

`GET /quotes/{symbol}` returns one quote object, not wrapped.

`GET /bars/{symbol}?interval=1d|1m&from=&to=` returns `{"bars":[...]}`. `interval` defaults to `1d`. Anything else is `400` `{"error":"interval must be 1d or 1m"}`. `from` and `to` are RFC3339 when present; a bad value is `400` `{"error":"from must be RFC3339"}` or the same for `to`. `1d` bars are the session day in Africa/Cairo and are kept. `1m` bars exist for pinned symbols and are kept 30 days. The response merges stored rows with the in-memory bar.

`GET /trades/{symbol}?limit=` returns `{"trades":[...]}`, newest first. Default limit 50, capped at 500. Trades older than 7 days are gone. Trades exist for pinned symbols.

`GET /books/{symbol}` returns one book, `{exchange, symbol, levels, ts}`. Each level is `{bid_price, bid_qty, ask_price, ask_qty}`, null where that side is empty. The book exists after the symbol is pinned and a depth message arrives, or from the last stored book. Otherwise `404`.

## Pins

`PUT /pins/{symbol}` is `204` with an empty body. The 21st distinct pinned symbol is `429` `{"error":"detail symbol cap"}`. Pinning is what starts depth, time-and-sales, and 1-minute bars. `DELETE /pins/{symbol}` is `204`. A feed key can pin.

## WebSocket

`GET /ws` upgrades. The playground cannot complete that upgrade; use a WebSocket client.

The first frame is text JSON:

```json
{"type":"snapshot","app":"borsax","quotes":[]}
```

`quotes` is the same set as `GET /quotes` with no filter. Later, changed quotes are pushed about every 200ms:

```json
{"type":"quote","app":"borsax","data":{}}
```

`data` is one quote. Every connected client receives quote frames. Book and trade frames go only to a client that subscribed that symbol:

```json
{"type":"book","app":"borsax","data":{}}
{"type":"trade","app":"borsax","data":{}}
```

Client frames:

| Send | Response |
| --- | --- |
| `{"action":"ping"}` | `{"type":"pong"}` |
| `{"action":"snapshot"}` | another snapshot |
| `{"action":"subscribe","symbol":"COMI","channels":["book","trades"]}` | no ack; book and trade frames follow |
| `{"action":"unsubscribe","symbol":"COMI"}` | no ack; that client's pin drops |
| anything else, or bad JSON | `{"type":"error","error":"unknown action"}` or `"bad message"` |

Empty `channels` means `book` and `trades`. Any other channel name is ignored. A subscribe past the 20-symbol cap returns `{"type":"error","error":"detail symbol cap"}` and does not pin. The outbound buffer is 64 frames; a full buffer drops that frame.

## Admin

`POST /login` body `{username, password}`. Success `200` `{token, token_id, expires_at}`. Bad credentials `401` `{"error":"invalid username or password"}`. Bad JSON `400` `{"error":"bad json"}`.

`GET /me` returns `{"username":"..."}`.

`POST /tokens` body `{name?, expires_at?}`. `name` defaults to `api`, max 64 characters. `expires_at` must be a future RFC3339 time when present. Success `201` is the key plus `token` (the secret, once). `GET /tokens` returns `{"tokens":[...]}` without secrets: `id`, `name`, `created_at`, `expires_at`, `last_used_at`, `request_count`, `ws_messages`, `bytes_in`, `bytes_out`. `GET /tokens/{id}` adds `daily`, rows dated in Africa/Cairo with those four counters. `PATCH /tokens/{id}` body `{expires_at}` is required; `null` clears expiry; a timestamp sets it. `DELETE /tokens/{id}` is `204`. A bad id is `400` `{"error":"bad id"}`. An unknown id is `404` `{"error":"not found"}`.

`GET /settings/mail` and `PUT /settings/mail`. `transport` is `off`, `smtp`, or `resend`. The response has `smtp_password_set` and `resend_api_key_set` booleans. The password and Resend key are never in the response. On PUT, omit a secret or send `""` to keep the saved one. `smtp` requires `smtp_host` and `mail_from`. `resend` requires `mail_from` and a key already saved or sent on this request. A bad transport is `400` `{"error":"transport must be off, smtp, or resend"}`. Until a row is saved, GET shows the env fallback (`MAIL_TRANSPORT`, default `off`).

Watchlists: `GET /watchlists` returns `{"watchlists":[...]}`. `POST` is `201`, `GET /watchlists/{id}` and `PUT` return one object `{id, name, symbols, created_at}`. `DELETE` is `204`. Body is `{name, symbols}`. `name` is required, max 64 characters. More than 200 symbols is `400` `{"error":"too many symbols"}`. Duplicate symbols are dropped. The stored `symbols` array is bare symbols (`COMI`), even when the request sent `CASE~COMI`. A duplicate name is `409` `{"error":"already exists"}`.

Alerts: `GET /alerts` returns `{"alerts":[...]}`. Order is not stable. `POST /alerts` body is `{symbol, kind, threshold, email, cooldown_seconds?}`. `kind` is `price_above`, `price_below`, `pct_above`, `pct_below`, or `volume_above`. Anything else is `400` `{"error":"unknown alert kind"}`. `email` must contain `@`, or `400` `{"error":"email is required"}`. `cooldown_seconds` defaults to `ALERT_COOLDOWN` (900). Success `201` is the rule with `id`, `exchange`, `symbol`, `enabled: true`. `DELETE /alerts/{id}` is `204`. Volume is the session total, so `volume_above` fires when the day's volume crosses `threshold`, then waits out the cooldown. `pct_*` compares `pct_change`. `price_*` compares `last`, then `close`.

## Holdings

Admin only. Cash and buying power are not in these responses.

`GET /portfolios` returns `{"portfolios":[{"sec_acc_num","status","imported_at","holdings"}]}`. `holdings` is a count.

`GET /portfolios/{account}/holdings` returns `{sec_acc_num, status, imported_at, holdings, totals}`. Each holding is `{exchange, symbol, description, quantity, avg_cost, last, market_value, cost, unrealized, weight}`. `cost` is quantity × lot size × average cost. Lot size below 1 is 1. `last` is the live quote last, otherwise the broker price from the import. `market_value` is quantity × lot size × last. `unrealized` is market value minus cost. `weight` is that row's market value divided by the account's valued total, times 100. When no price exists, `last`, `market_value`, `unrealized`, and `weight` are omitted. `totals.cost` sums every row. `totals.market_value` sums priced rows and is omitted when that sum is not positive. `totals.unrealized` is omitted when any row has no price. An unknown account is `404`.

`POST /portfolios/import` has no body. It reuses the open price session. Success is `200` and the same body as `GET /portfolios`. The price session being down is `503` `{"error":"price session down"}`. Any other fetch failure is `503` `{"error":"portfolio import failed"}`. A failed import leaves the previous book in place. A holdings reply with no header, or a content row whose field count does not match the header, is that failure. A header with no rows clears that account. An empty account list from the broker does not wipe stored holdings.

`POST /statements` body `{sec_acc_num?}` freezes the valued book. Success `201` `{id, sec_acc_num, as_of}`. Omit `sec_acc_num` only when exactly one portfolio is stored. Zero portfolios is `404` `{"error":"not found"}`. Several portfolios and no account is `400` `{"error":"sec_acc_num is required"}`.

`GET /statements` returns `{"statements":[{"id","sec_acc_num","as_of"}]}`.

`GET /statements/{id}` is `200` `Content-Type: application/pdf` and `Content-Disposition: attachment`. The body is the PDF of the frozen snapshot, not a new valuation. An unknown id is `404`. The filename is `holdings-<account>.pdf` with characters outside letters, digits, `-`, and `_` removed from the account.
