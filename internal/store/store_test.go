package store

import (
	"context"
	"os"
	"testing"
	"time"

	"borsax/internal/market"
)

func TestPostgresRoundTrip(t *testing.T) {
	url := os.Getenv("BORSAX_TEST_DATABASE")
	if url == "" {
		t.Skip("set BORSAX_TEST_DATABASE to run")
	}
	ctx := context.Background()
	st, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 16, 0, 0, 0, 0, time.UTC)
	inst := market.Instrument{Exchange: "CASE", Symbol: "COMI", Name: "CIB", Meta: map[string]string{"EXCHANGE": "CASE"}, UpdatedAt: now}
	if err := st.UpsertInstruments(ctx, []market.Instrument{inst}); err != nil {
		t.Fatal(err)
	}
	q := market.Quote{Exchange: "CASE", Symbol: "COMI", Last: market.F(10), Volume: market.F(3), UpdatedAt: now}
	if err := st.UpsertQuotes(ctx, []market.Quote{q}); err != nil {
		t.Fatal(err)
	}
	got, err := st.LoadQuotes(ctx)
	if err != nil || len(got) == 0 || got[0].Last == nil || *got[0].Last != 10 {
		t.Fatalf("quotes %v %+v", err, got)
	}
	bar := market.Bar{Exchange: "CASE", Symbol: "COMI", Interval: "1d", Bucket: now, Open: 9, High: 11, Low: 8, Close: 10, Volume: 3}
	if err := st.UpsertBars(ctx, []market.Bar{bar}); err != nil {
		t.Fatal(err)
	}
	bars, err := st.ListBars(ctx, "CASE", "COMI", "1d", time.Time{}, time.Time{})
	if err != nil || len(bars) != 1 || bars[0].Close != 10 {
		t.Fatalf("bars %v %+v", err, bars)
	}
	tr := market.Trade{Exchange: "CASE", Symbol: "COMI", TS: now, Price: market.F(10), Size: market.F(1), Side: "B"}
	if err := st.InsertTrades(ctx, []market.Trade{tr}); err != nil {
		t.Fatal(err)
	}
	book := market.Book{Exchange: "CASE", Symbol: "COMI", UpdatedAt: now, Levels: []market.Level{{BidPrice: market.F(9), BidQty: market.F(1)}}}
	if err := st.UpsertBook(ctx, book); err != nil {
		t.Fatal(err)
	}
	loaded, ok, err := st.GetBook(ctx, "CASE", "COMI")
	if err != nil || !ok || len(loaded.Levels) != 1 {
		t.Fatalf("book %v %v %+v", err, ok, loaded)
	}
}

func TestReplaceDropsSoldSymbol(t *testing.T) {
	url := os.Getenv("BORSAX_TEST_DATABASE")
	if url == "" {
		t.Skip("set BORSAX_TEST_DATABASE to run")
	}
	ctx := context.Background()
	st, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	before, err := st.ListPortfolios(ctx)
	if err != nil {
		t.Fatal(err)
	}
	saved := make([]market.Portfolio, 0, len(before))
	for _, row := range before {
		book, err := st.Portfolio(ctx, row.Account)
		if err != nil {
			t.Fatal(err)
		}
		saved = append(saved, book)
	}
	defer st.ReplacePortfolios(ctx, saved)

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	withSold := append(append([]market.Portfolio{}, saved...), market.Portfolio{
		Account:    "TEST-ACC",
		Status:     "1",
		ImportedAt: now,
		Holdings: []market.Holding{
			{Exchange: "CASE", Symbol: "KEPT", Description: "kept", Quantity: 1, AvgCost: 2, LotSize: 1},
			{Exchange: "CASE", Symbol: "SOLD", Description: "sold", Quantity: 3, AvgCost: 4, LotSize: 1},
		},
	})
	if err := st.ReplacePortfolios(ctx, withSold); err != nil {
		t.Fatal(err)
	}
	kept := append(append([]market.Portfolio{}, saved...), market.Portfolio{
		Account:    "TEST-ACC",
		Status:     "1",
		ImportedAt: now,
		Holdings: []market.Holding{
			{Exchange: "CASE", Symbol: "KEPT", Description: "kept", Quantity: 1, AvgCost: 2, LotSize: 1},
		},
	})
	if err := st.ReplacePortfolios(ctx, kept); err != nil {
		t.Fatal(err)
	}
	book, err := st.Portfolio(ctx, "TEST-ACC")
	if err != nil {
		t.Fatal(err)
	}
	if len(book.Holdings) != 1 || book.Holdings[0].Symbol != "KEPT" {
		t.Fatalf("holdings %+v", book.Holdings)
	}
}
