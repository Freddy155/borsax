package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"borsax/internal/market"
)

type PortfolioSummary struct {
	Account    string    `json:"sec_acc_num"`
	Status     string    `json:"status"`
	ImportedAt time.Time `json:"imported_at"`
	Holdings   int       `json:"holdings"`
}

type StatementMeta struct {
	ID      int64     `json:"id"`
	Account string    `json:"sec_acc_num"`
	AsOf    time.Time `json:"as_of"`
}

type Statement struct {
	StatementMeta
	ImportedAt time.Time              `json:"imported_at"`
	Lines      []market.StatementLine `json:"lines"`
	Totals     market.StatementTotals `json:"totals"`
}

type frozenPositions struct {
	ImportedAt time.Time              `json:"imported_at"`
	Lines      []market.StatementLine `json:"lines"`
}

// ReplacePortfolios writes the imported book. Holdings missing from an account are deleted,
// and accounts missing from the pull are deleted.
func (s *Store) ReplacePortfolios(ctx context.Context, books []market.Portfolio) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	keep := make([]string, 0, len(books))
	now := time.Now().UTC()
	for _, book := range books {
		imported := book.ImportedAt
		if imported.IsZero() {
			imported = now
		}
		raw := book.Raw
		if raw == nil {
			raw = map[string]string{}
		}
		encoded, err := json.Marshal(raw)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO portfolios (sec_acc_num, status, raw, imported_at)
			VALUES ($1, $2, $3::jsonb, $4)
			ON CONFLICT (sec_acc_num) DO UPDATE
			SET status = EXCLUDED.status, raw = EXCLUDED.raw, imported_at = EXCLUDED.imported_at`,
			book.Account, book.Status, string(encoded), imported); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM holdings WHERE sec_acc_num = $1`, book.Account); err != nil {
			return err
		}
		for _, holding := range book.Holdings {
			lot := holding.LotSize
			if lot < 1 {
				lot = 1
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO holdings (
					sec_acc_num, exchange, symbol, quantity, avg_cost, lot_size, description, market_price)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
				ON CONFLICT (sec_acc_num, exchange, symbol) DO UPDATE SET
					quantity = EXCLUDED.quantity, avg_cost = EXCLUDED.avg_cost, lot_size = EXCLUDED.lot_size,
					description = EXCLUDED.description, market_price = EXCLUDED.market_price`,
				book.Account, holding.Exchange, holding.Symbol, holding.Quantity, holding.AvgCost,
				lot, holding.Description, holding.MarketPrice); err != nil {
				return err
			}
		}
		keep = append(keep, book.Account)
	}
	if len(keep) == 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM portfolios`); err != nil {
			return err
		}
	} else if _, err := tx.Exec(ctx, `DELETE FROM portfolios WHERE NOT (sec_acc_num = ANY($1))`, keep); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) ListPortfolios(ctx context.Context) ([]PortfolioSummary, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.sec_acc_num, p.status, p.imported_at, count(h.symbol)
		FROM portfolios p
		LEFT JOIN holdings h USING (sec_acc_num)
		GROUP BY p.sec_acc_num
		ORDER BY p.sec_acc_num`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PortfolioSummary
	for rows.Next() {
		var row PortfolioSummary
		var n int64
		if err := rows.Scan(&row.Account, &row.Status, &row.ImportedAt, &n); err != nil {
			return nil, err
		}
		row.Holdings = int(n)
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Store) Portfolio(ctx context.Context, account string) (market.Portfolio, error) {
	var book market.Portfolio
	var raw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT sec_acc_num, status, raw, imported_at FROM portfolios WHERE sec_acc_num = $1`, account).
		Scan(&book.Account, &book.Status, &raw, &book.ImportedAt)
	if err == pgx.ErrNoRows {
		return market.Portfolio{}, ErrNotFound
	}
	if err != nil {
		return market.Portfolio{}, err
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &book.Raw)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT exchange, symbol, description, quantity, avg_cost, lot_size, market_price
		FROM holdings WHERE sec_acc_num = $1 ORDER BY symbol`, account)
	if err != nil {
		return market.Portfolio{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var holding market.Holding
		if err := rows.Scan(&holding.Exchange, &holding.Symbol, &holding.Description,
			&holding.Quantity, &holding.AvgCost, &holding.LotSize, &holding.MarketPrice); err != nil {
			return market.Portfolio{}, err
		}
		book.Holdings = append(book.Holdings, holding)
	}
	return book, rows.Err()
}

func (s *Store) InsertStatement(ctx context.Context, account string, asOf, importedAt time.Time, lines []market.StatementLine, totals market.StatementTotals) (Statement, error) {
	if lines == nil {
		lines = []market.StatementLine{}
	}
	positions, err := json.Marshal(frozenPositions{ImportedAt: importedAt, Lines: lines})
	if err != nil {
		return Statement{}, err
	}
	encodedTotals, err := json.Marshal(totals)
	if err != nil {
		return Statement{}, err
	}
	var id int64
	err = s.pool.QueryRow(ctx, `
		INSERT INTO holding_statements (sec_acc_num, as_of, positions, totals)
		VALUES ($1, $2, $3::jsonb, $4::jsonb) RETURNING id`,
		account, asOf, string(positions), string(encodedTotals)).Scan(&id)
	if err != nil {
		return Statement{}, err
	}
	return Statement{
		StatementMeta: StatementMeta{ID: id, Account: account, AsOf: asOf},
		ImportedAt:    importedAt,
		Lines:         lines,
		Totals:        totals,
	}, nil
}

func (s *Store) ListStatements(ctx context.Context) ([]StatementMeta, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, sec_acc_num, as_of FROM holding_statements ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StatementMeta
	for rows.Next() {
		var row StatementMeta
		if err := rows.Scan(&row.ID, &row.Account, &row.AsOf); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Store) Statement(ctx context.Context, id int64) (Statement, error) {
	var row Statement
	var positions, totals []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id, sec_acc_num, as_of, positions, totals FROM holding_statements WHERE id = $1`, id).
		Scan(&row.ID, &row.Account, &row.AsOf, &positions, &totals)
	if err == pgx.ErrNoRows {
		return Statement{}, ErrNotFound
	}
	if err != nil {
		return Statement{}, err
	}
	var frozen frozenPositions
	if err := json.Unmarshal(positions, &frozen); err != nil {
		return Statement{}, err
	}
	if err := json.Unmarshal(totals, &row.Totals); err != nil {
		return Statement{}, err
	}
	row.ImportedAt = frozen.ImportedAt
	row.Lines = frozen.Lines
	if row.Lines == nil {
		row.Lines = []market.StatementLine{}
	}
	return row, nil
}
