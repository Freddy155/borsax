package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"borsax/internal/market"
	"borsax/migrations"
)

type Store struct {
	pool *pgxpool.Pool
}

func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, migrations.SQL); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, migrations.Next); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, migrations.Accounts); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, migrations.Admin); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, migrations.Portfolio); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES (1),(2),(3),(4),(5) ON CONFLICT DO NOTHING`)
	return err
}

func (s *Store) UpsertInstruments(ctx context.Context, rows []market.Instrument) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, row := range rows {
		if row.Meta == nil {
			row.Meta = map[string]string{}
		}
		meta, err := json.Marshal(row.Meta)
		if err != nil {
			return err
		}
		kind := row.Kind
		if kind == "" {
			kind = "equity"
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO instruments (exchange, symbol, name, meta, kind, updated_at)
			VALUES ($1,$2,$3,$4::jsonb,$5,$6)
			ON CONFLICT (exchange, symbol) DO UPDATE
			SET name = EXCLUDED.name, meta = EXCLUDED.meta, kind = EXCLUDED.kind, updated_at = EXCLUDED.updated_at`,
			row.Exchange, row.Symbol, row.Name, string(meta), kind, row.UpdatedAt)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// DropAbsent removes instruments and latest quotes the master no longer lists.
// An empty keep is a no-op so a failed fetch cannot wipe the tables.
func (s *Store) DropAbsent(ctx context.Context, keep []market.Instrument) error {
	if len(keep) == 0 {
		return nil
	}
	ex := make([]string, len(keep))
	sym := make([]string, len(keep))
	for i, row := range keep {
		ex[i] = row.Exchange
		sym[i] = row.Symbol
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	const drop = `
		DELETE FROM %s AS t
		WHERE NOT EXISTS (
			SELECT 1 FROM unnest($1::text[], $2::text[]) AS k(exchange, symbol)
			WHERE k.exchange = t.exchange AND k.symbol = t.symbol)`
	for _, table := range []string{"quotes_latest", "instruments"} {
		if _, err = tx.Exec(ctx, fmt.Sprintf(drop, table), ex, sym); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) LoadInstruments(ctx context.Context) ([]market.Instrument, error) {
	rows, err := s.pool.Query(ctx, `SELECT exchange, symbol, name, kind, meta, updated_at FROM instruments`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []market.Instrument
	for rows.Next() {
		var row market.Instrument
		var meta []byte
		if err := rows.Scan(&row.Exchange, &row.Symbol, &row.Name, &row.Kind, &meta, &row.UpdatedAt); err != nil {
			return nil, err
		}
		if len(meta) > 0 {
			_ = json.Unmarshal(meta, &row.Meta)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Store) UpsertQuotes(ctx context.Context, rows []market.Quote) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	batch := &pgx.Batch{}
	for _, q := range rows {
		batch.Queue(`
			INSERT INTO quotes_latest (
				exchange, symbol, last, bid, ask, bid_qty, ask_qty, last_qty,
				change, pct_change, volume, high, low, open, close, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
			ON CONFLICT (exchange, symbol) DO UPDATE SET
				last=EXCLUDED.last, bid=EXCLUDED.bid, ask=EXCLUDED.ask,
				bid_qty=EXCLUDED.bid_qty, ask_qty=EXCLUDED.ask_qty, last_qty=EXCLUDED.last_qty,
				change=EXCLUDED.change, pct_change=EXCLUDED.pct_change, volume=EXCLUDED.volume,
				high=EXCLUDED.high, low=EXCLUDED.low, open=EXCLUDED.open, close=EXCLUDED.close,
				updated_at=EXCLUDED.updated_at`,
			q.Exchange, q.Symbol, q.Last, q.Bid, q.Ask, q.BidQty, q.AskQty, q.LastQty,
			q.Change, q.PctChange, q.Volume, q.High, q.Low, q.Open, q.Close, q.UpdatedAt)
	}
	br := tx.SendBatch(ctx, batch)
	for range rows {
		if _, err = br.Exec(); err != nil {
			br.Close()
			return err
		}
	}
	if err = br.Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) LoadQuotes(ctx context.Context) ([]market.Quote, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT exchange, symbol, last, bid, ask, bid_qty, ask_qty, last_qty,
		       change, pct_change, volume, high, low, open, close, updated_at
		FROM quotes_latest`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []market.Quote
	for rows.Next() {
		var q market.Quote
		if err := rows.Scan(
			&q.Exchange, &q.Symbol, &q.Last, &q.Bid, &q.Ask, &q.BidQty, &q.AskQty, &q.LastQty,
			&q.Change, &q.PctChange, &q.Volume, &q.High, &q.Low, &q.Open, &q.Close, &q.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *Store) UpsertBars(ctx context.Context, rows []market.Bar) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	batch := &pgx.Batch{}
	for _, b := range rows {
		batch.Queue(`
			INSERT INTO bars (exchange, symbol, interval, bucket, open, high, low, close, volume)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
			ON CONFLICT (exchange, symbol, interval, bucket) DO UPDATE SET
				open=EXCLUDED.open, high=EXCLUDED.high, low=EXCLUDED.low,
				close=EXCLUDED.close, volume=EXCLUDED.volume`,
			b.Exchange, b.Symbol, b.Interval, b.Bucket, b.Open, b.High, b.Low, b.Close, b.Volume)
	}
	br := tx.SendBatch(ctx, batch)
	for range rows {
		if _, err = br.Exec(); err != nil {
			br.Close()
			return err
		}
	}
	if err = br.Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) ListBars(ctx context.Context, exchange, symbol, interval string, from, to time.Time) ([]market.Bar, error) {
	q := `SELECT exchange, symbol, interval, bucket, open, high, low, close, volume
	      FROM bars WHERE exchange=$1 AND symbol=$2 AND interval=$3`
	args := []any{exchange, symbol, interval}
	if !from.IsZero() {
		args = append(args, from)
		q += fmt.Sprintf(" AND bucket >= $%d", len(args))
	}
	if !to.IsZero() {
		args = append(args, to)
		q += fmt.Sprintf(" AND bucket <= $%d", len(args))
	}
	q += ` ORDER BY bucket`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []market.Bar
	for rows.Next() {
		var b market.Bar
		if err := rows.Scan(&b.Exchange, &b.Symbol, &b.Interval, &b.Bucket, &b.Open, &b.High, &b.Low, &b.Close, &b.Volume); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) LoadBarsSince(ctx context.Context, interval string, since time.Time) ([]market.Bar, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT exchange, symbol, interval, bucket, open, high, low, close, volume
		FROM bars WHERE interval=$1 AND bucket >= $2`, interval, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []market.Bar
	for rows.Next() {
		var b market.Bar
		if err := rows.Scan(&b.Exchange, &b.Symbol, &b.Interval, &b.Bucket, &b.Open, &b.High, &b.Low, &b.Close, &b.Volume); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) InsertTrades(ctx context.Context, rows []market.Trade) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, t := range rows {
		_, err = tx.Exec(ctx, `
			INSERT INTO trades (exchange, symbol, ts, price, size, side, seq, feed_time)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			t.Exchange, t.Symbol, t.TS, t.Price, t.Size, nullIfEmpty(t.Side), t.Seq, nullIfEmpty(t.FeedTime))
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) ListTrades(ctx context.Context, exchange, symbol string, limit int) ([]market.Trade, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT exchange, symbol, ts, price, size, side, seq, feed_time
		FROM trades WHERE exchange=$1 AND symbol=$2
		ORDER BY ts DESC LIMIT $3`, exchange, symbol, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []market.Trade
	for rows.Next() {
		var t market.Trade
		var side, feed *string
		if err := rows.Scan(&t.Exchange, &t.Symbol, &t.TS, &t.Price, &t.Size, &side, &t.Seq, &feed); err != nil {
			return nil, err
		}
		if side != nil {
			t.Side = *side
		}
		if feed != nil {
			t.FeedTime = *feed
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) UpsertBook(ctx context.Context, book market.Book) error {
	if book.Levels == nil {
		book.Levels = []market.Level{}
	}
	raw, err := json.Marshal(book.Levels)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO books_latest (exchange, symbol, levels, updated_at)
		VALUES ($1,$2,$3::jsonb,$4)
		ON CONFLICT (exchange, symbol) DO UPDATE
		SET levels=EXCLUDED.levels, updated_at=EXCLUDED.updated_at`,
		book.Exchange, book.Symbol, string(raw), book.UpdatedAt)
	return err
}

func (s *Store) GetBook(ctx context.Context, exchange, symbol string) (market.Book, bool, error) {
	var book market.Book
	var raw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT exchange, symbol, levels, updated_at FROM books_latest
		WHERE exchange=$1 AND symbol=$2`, exchange, symbol).Scan(&book.Exchange, &book.Symbol, &raw, &book.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return market.Book{}, false, nil
		}
		return market.Book{}, false, err
	}
	if err := json.Unmarshal(raw, &book.Levels); err != nil {
		return market.Book{}, false, err
	}
	return book, true, nil
}

func (s *Store) DeleteOldTrades(ctx context.Context, before time.Time) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM trades WHERE ts < $1`, before)
	return err
}

func (s *Store) DeleteOldBars(ctx context.Context, interval string, before time.Time) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM bars WHERE interval=$1 AND bucket < $2`, interval, before)
	return err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
