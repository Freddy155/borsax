package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"borsax/internal/config"
	"borsax/internal/ingest"
	"borsax/internal/market"
	"borsax/internal/store"
)

func TestMergeTradesKeepsSameSecondPrints(t *testing.T) {
	ts := time.Date(2026, 12, 13, 10, 15, 1, 0, time.UTC)
	hot := []market.Trade{
		{Exchange: "CASE", Symbol: "COMI", TS: ts, Price: market.F(10.5), Size: market.F(1), Side: "B"},
		{Exchange: "CASE", Symbol: "COMI", TS: ts, Price: market.F(10.5), Size: market.F(2), Side: "B"},
	}
	stored := []market.Trade{
		{Exchange: "CASE", Symbol: "COMI", TS: ts, Price: market.F(10.5), Size: market.F(1), Side: "B"},
	}
	if got := mergeTrades(hot, stored, 10); len(got) != 2 {
		t.Fatalf("same second: %d", len(got))
	}
	seq := int64(9)
	dup := market.Trade{Exchange: "CASE", Symbol: "COMI", TS: ts, Price: market.F(1), Size: market.F(1), Side: "S", Seq: &seq}
	if got := mergeTrades([]market.Trade{dup}, []market.Trade{dup}, 10); len(got) != 1 {
		t.Fatalf("seq: %d", len(got))
	}
	empty, err := json.Marshal(map[string]any{"trades": mergeTrades(nil, nil, 50)})
	if err != nil || string(empty) != `{"trades":[]}` {
		t.Fatalf("empty trades %s %v", empty, err)
	}
}

func TestQuotesAndAuth(t *testing.T) {
	cfg := config.Config{Exchange: "CASE", MaxDetail: 20}
	h := ingest.New(cfg, nil)
	h.ApplyQuote(market.Quote{Exchange: "CASE", Symbol: "COMI", Name: "CIB", PctChange: market.F(1.5), Volume: market.F(10), UpdatedAt: time.Now()})
	h.ApplyQuote(market.Quote{Exchange: "CASE", Symbol: "EAST", Name: "Eastern", PctChange: market.F(-2), Volume: market.F(50), UpdatedAt: time.Now()})
	api := New(cfg, h, nil)
	api.staticFeed = "secret"
	srv := api.Handler()

	req := httptest.NewRequest(http.MethodGet, "/quotes?sort=pct_change&dir=desc", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d", rec.Code)
	}

	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Quotes []market.Quote `json:"quotes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Quotes) != 2 || body.Quotes[0].Symbol != "COMI" {
		t.Fatalf("%+v", body.Quotes)
	}

	req = httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPut, "/pins/COMI", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("pin %d", rec.Code)
	}

	var health map[string]any
	if err := json.Unmarshal(recBody(t, srv, http.MethodGet, "/health"), &health); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"last_error", "stale", "backfill"} {
		if _, ok := health[key]; !ok {
			t.Fatalf("health missing %s: %v", key, health)
		}
	}
	if health["ok"] != false || health["symbols"] != float64(2) {
		t.Fatalf("health %+v", health)
	}

	filtered := recBody(t, srv, http.MethodGet, "/quotes?min_pct=0")
	if err := json.Unmarshal(filtered, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Quotes) != 1 || body.Quotes[0].Symbol != "COMI" {
		t.Fatalf("filter %+v", body.Quotes)
	}

	h.ApplyQuote(market.Quote{Exchange: "CASE", Symbol: "EGX30", Last: market.F(100), UpdatedAt: time.Now()})
	var indices struct {
		Indices []market.Quote `json:"indices"`
	}
	if err := json.Unmarshal(recBody(t, srv, http.MethodGet, "/indices"), &indices); err != nil {
		t.Fatal(err)
	}
	if len(indices.Indices) != 4 || indices.Indices[0].Symbol != "EGX30" || indices.Indices[0].Last == nil || *indices.Indices[0].Last != 100 || indices.Indices[1].Symbol != "EGX33" || indices.Indices[2].Symbol != "EGX70" || indices.Indices[3].Symbol != "EGX100" {
		t.Fatalf("indices %+v", indices.Indices)
	}
	accountReq := httptest.NewRequest(http.MethodPost, "/accounts", bytes.NewReader([]byte(`{"email":"a@b.c","password":"longenough"}`)))
	accountReq.Header.Set("Authorization", "Bearer secret")
	accountRec := httptest.NewRecorder()
	srv.ServeHTTP(accountRec, accountReq)
	if accountRec.Code != http.StatusNotFound {
		t.Fatalf("account %d %s", accountRec.Code, accountRec.Body.String())
	}
	keyReq := httptest.NewRequest(http.MethodPost, "/tokens", bytes.NewReader([]byte(`{"name":"desk"}`)))
	keyReq.Header.Set("Authorization", "Bearer secret")
	keyRec := httptest.NewRecorder()
	srv.ServeHTTP(keyRec, keyReq)
	if keyRec.Code != http.StatusForbidden {
		t.Fatalf("feed key on admin route %d", keyRec.Code)
	}

	open := httptest.NewRecorder()
	srv.ServeHTTP(open, httptest.NewRequest(http.MethodGet, "/quotes?token=secret", nil))
	if open.Code != http.StatusOK {
		t.Fatalf("token query %d", open.Code)
	}

	alertReq := httptest.NewRequest(http.MethodPost, "/alerts", bytes.NewReader([]byte(`{"symbol":"COMI","kind":"price_above","threshold":1,"email":"a@b.c"}`)))
	alertReq.Header.Set("Authorization", "Bearer secret")
	alertRec := httptest.NewRecorder()
	srv.ServeHTTP(alertRec, alertReq)
	if alertRec.Code != http.StatusForbidden {
		t.Fatalf("alert %d %s", alertRec.Code, alertRec.Body.String())
	}
}

func TestAuthFailure(t *testing.T) {
	code, msg := authFailure(store.ErrNotFound)
	if code != http.StatusUnauthorized || msg != "unauthorized" {
		t.Fatalf("missing %d %s", code, msg)
	}
	code, msg = authFailure(errors.New("dial tcp 127.0.0.1:5432"))
	if code != http.StatusServiceUnavailable || msg != "unavailable" {
		t.Fatalf("database %d %s", code, msg)
	}
}

func TestSortPutsMissingPriceLast(t *testing.T) {
	rows := []market.Quote{
		{Symbol: "NONE"},
		{Symbol: "CHEAP", Last: market.F(1)},
		{Symbol: "RICH", Last: market.F(5)},
	}
	sortQuotes(rows, "price", "asc")
	if rows[0].Symbol != "CHEAP" || rows[1].Symbol != "RICH" || rows[2].Symbol != "NONE" {
		t.Fatalf("asc %s %s %s", rows[0].Symbol, rows[1].Symbol, rows[2].Symbol)
	}
	sortQuotes(rows, "price", "desc")
	if rows[0].Symbol != "RICH" || rows[1].Symbol != "CHEAP" || rows[2].Symbol != "NONE" {
		t.Fatalf("desc %s %s %s", rows[0].Symbol, rows[1].Symbol, rows[2].Symbol)
	}
}

func TestBadQuoteFilter(t *testing.T) {
	cfg := config.Config{Exchange: "CASE", MaxDetail: 20}
	api := New(cfg, ingest.New(cfg, nil), nil)
	api.staticFeed = "secret"
	req := httptest.NewRequest(http.MethodGet, "/quotes?min_price=10abc", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("min_price %d %s", rec.Code, rec.Body.String())
	}
}

func TestBadBarRange(t *testing.T) {
	cfg := config.Config{Exchange: "CASE", MaxDetail: 20}
	api := New(cfg, ingest.New(cfg, nil), nil)
	api.staticFeed = "secret"
	req := httptest.NewRequest(http.MethodGet, "/bars/COMI?from=2026-12-12", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("from %d %s", rec.Code, rec.Body.String())
	}
}

func TestBearerAndEmptyLists(t *testing.T) {
	cfg := config.Config{Exchange: "CASE", MaxDetail: 20}
	h := ingest.New(cfg, nil)
	h.ApplyQuote(market.Quote{Exchange: "CASE", Symbol: "COMI", Name: "CIB", UpdatedAt: time.Now()})
	api := New(cfg, h, nil)
	api.staticFeed = "secret"
	req := httptest.NewRequest(http.MethodGet, "/quotes?q=ZZZZ", nil)
	req.Header.Set("Authorization", "bearer secret")
	rec := httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"quotes":[]`)) {
		t.Fatalf("quotes %d %s", rec.Code, rec.Body.String())
	}
	inst := httptest.NewRequest(http.MethodGet, "/instruments?q=ZZZZ", nil)
	inst.Header.Set("Authorization", "bearer secret")
	rec = httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, inst)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"instruments":[]`)) {
		t.Fatalf("instruments %d %s", rec.Code, rec.Body.String())
	}
}

func TestLoginBodyCap(t *testing.T) {
	cfg := config.Config{Exchange: "CASE", MaxDetail: 20}
	srv := New(cfg, ingest.New(cfg, nil), nil).Handler()
	body := append([]byte(`{"username":"`), bytes.Repeat([]byte("a"), 1<<20)...)
	req := httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !bytes.Contains(rec.Body.Bytes(), []byte("bad json")) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func recBody(t *testing.T, srv http.Handler, method, path string) []byte {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %d %s", path, rec.Code, rec.Body.String())
	}
	return rec.Body.Bytes()
}
