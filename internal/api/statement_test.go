package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"borsax/internal/config"
	"borsax/internal/ingest"
	"borsax/internal/market"
	"borsax/internal/store"
)

func TestStatementPDFIncludesSymbol(t *testing.T) {
	last := 8.0
	value := 80.0
	gain := 30.0
	weight := 100.0
	row := store.Statement{
		StatementMeta: store.StatementMeta{
			ID:      1,
			Account: "A1",
			AsOf:    time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
		},
		ImportedAt: time.Date(2026, 12, 13, 11, 0, 0, 0, time.UTC),
		Lines: []market.StatementLine{{
			Exchange:    "CASE",
			Symbol:      "COMI",
			Description: "CIB البنك",
			Quantity:    10,
			AvgCost:     5,
			Last:        &last,
			MarketValue: &value,
			Cost:        50,
			Unrealized:  &gain,
			Weight:      &weight,
		}},
		Totals: market.StatementTotals{Cost: 50, MarketValue: &value, Unrealized: &gain},
	}
	pdf, err := renderStatement(row)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF")) || !bytes.Contains(pdf, []byte("COMI")) {
		t.Fatalf("pdf %d bytes, prefix %q", len(pdf), pdf[:min(8, len(pdf))])
	}
}

func TestStatementTotalUsesRoundedWeights(t *testing.T) {
	w := 100.0 / 3
	lines := make([]market.StatementLine, 3)
	for i := range lines {
		weight := w
		lines[i] = market.StatementLine{Symbol: "S", Quantity: 1, Weight: &weight}
	}
	pdf, err := renderStatement(store.Statement{Lines: lines})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(pdf, []byte("99.9%")) || bytes.Contains(pdf, []byte("100.0%")) {
		t.Fatal("total weight")
	}
}

func TestDocsArePublic(t *testing.T) {
	cfg := config.Config{Exchange: "CASE", MaxDetail: 20}
	srv := New(cfg, ingest.New(cfg, nil), nil).Handler()
	docs := httptest.NewRecorder()
	srv.ServeHTTP(docs, httptest.NewRequest(http.MethodGet, "/docs", nil))
	if docs.Code != http.StatusOK || !bytes.Contains(docs.Body.Bytes(), []byte("@scalar/api-reference")) {
		t.Fatalf("docs %d %s", docs.Code, docs.Body.String())
	}
	spec := httptest.NewRecorder()
	srv.ServeHTTP(spec, httptest.NewRequest(http.MethodGet, "/openapi.yaml", nil))
	if spec.Code != http.StatusOK || !bytes.Contains(spec.Body.Bytes(), []byte("/portfolios/import")) {
		t.Fatalf("spec %d", spec.Code)
	}
}

func TestFeedKeyCannotReadPortfolios(t *testing.T) {
	cfg := config.Config{Exchange: "CASE", MaxDetail: 20}
	api := New(cfg, ingest.New(cfg, nil), nil)
	api.staticFeed = "secret"
	req := httptest.NewRequest(http.MethodGet, "/portfolios", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("feed key %d %s", rec.Code, rec.Body.String())
	}
}
