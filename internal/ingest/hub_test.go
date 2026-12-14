package ingest

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"borsax/internal/config"
	"borsax/internal/market"
)

func TestHealthMessageHidesBrokerPayload(t *testing.T) {
	token := "SECRETTOKEN"
	got := healthMessage(fmt.Errorf("invalid SVR_INF %q", "id,host:9006,a,b,"+token+",c"))
	if got != "price login failed" {
		t.Fatal(got)
	}
	got = healthMessage(fmt.Errorf("unexpected trade response: map[SESN_ID:sess-1]"))
	if got != "trade login failed" {
		t.Fatal(got)
	}
	got = healthMessage(fmt.Errorf("dial tcp 10.1.2.3:9006: i/o timeout"))
	if got != "price session ended" {
		t.Fatal(got)
	}
}

func TestSetInstrumentsDropsAbsent(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20}, nil)
	h.SetInstruments([]market.Instrument{
		{Exchange: "CASE", Symbol: "EGX100", Name: "stale", Kind: "index"},
		{Exchange: "CASE", Symbol: "EGX30", Name: "EGX 30", Kind: "index"},
	})
	now := time.Date(2026, 12, 14, 11, 31, 7, 0, time.UTC)
	h.ApplyQuote(market.Quote{Exchange: "CASE", Symbol: "EGX100", Last: market.F(0), UpdatedAt: now})
	h.ApplyQuote(market.Quote{Exchange: "CASE", Symbol: "EGX30", Last: market.F(49545), UpdatedAt: now})
	h.SetInstruments([]market.Instrument{
		{Exchange: "CASE", Symbol: "EGX30", Name: "EGX 30", Kind: "index"},
	})
	if _, ok := h.Quote("EGX100"); ok {
		t.Fatal("stale quote kept")
	}
	if rows := h.Instruments("EGX100", ""); len(rows) != 0 {
		t.Fatalf("stale name kept %+v", rows)
	}
	q, ok := h.Quote("EGX30")
	if !ok || q.Last == nil || *q.Last != 49545 || q.Name != "EGX 30" {
		t.Fatalf("%+v %v", q, ok)
	}
}

func TestZeroCloseUsesLast(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20}, nil)
	h.ApplyQuote(market.Quote{
		Exchange: "CASE", Symbol: "EGX30",
		UpdatedAt: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
		Open:      market.F(10), High: market.F(11), Low: market.F(9), Last: market.F(12), Close: market.F(0), Volume: market.F(3),
	})
	bars := h.Bars("EGX30", "1d")
	if len(bars) != 1 || bars[0].Close != 12 || bars[0].Open != 10 {
		t.Fatalf("%+v", bars)
	}
}

func TestHistoryBarUsesCairoDay(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20}, nil)
	h.AddDailyBars([]market.Bar{{
		Exchange: "CASE", Symbol: "EGX30",
		Bucket: time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC),
		Close:  1,
	}})
	bars := h.Bars("EGX30", "1d")
	want := time.Date(2026, 12, 13, 0, 0, 0, 0, h.loc).UTC()
	if len(bars) != 1 || !bars[0].Bucket.Equal(want) || bars[0].Close != 1 {
		t.Fatalf("%+v want %s", bars, want)
	}
}

func TestDailyAndMinuteBars(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20}, nil)
	at := time.Date(2026, 1, 15, 23, 30, 0, 0, time.UTC) // 01:30 next day in Cairo
	h.ApplyQuote(market.Quote{
		Exchange: "CASE", Symbol: "COMI", UpdatedAt: at,
		Open: market.F(10), High: market.F(12), Low: market.F(9), Last: market.F(11), Volume: market.F(1000),
	})
	bars := h.Bars("COMI", "1d")
	if len(bars) != 1 {
		t.Fatalf("daily bars %d", len(bars))
	}
	wantDay := time.Date(2026, 1, 16, 0, 0, 0, 0, h.loc).UTC()
	if !bars[0].Bucket.Equal(wantDay) || bars[0].Close != 11 || bars[0].Volume != 1000 {
		t.Fatalf("bar %+v want bucket %s", bars[0], wantDay)
	}
	same := time.Date(2026, 1, 15, 21, 0, 0, 0, time.UTC) // still 15 Jan in Cairo
	h.ApplyQuote(market.Quote{
		Exchange: "CASE", Symbol: "EAST", UpdatedAt: same,
		Open: market.F(1), High: market.F(1), Low: market.F(1), Last: market.F(1),
	})
	east := h.Bars("EAST", "1d")
	if len(east) != 1 || !east[0].Bucket.Equal(time.Date(2026, 1, 15, 0, 0, 0, 0, h.loc).UTC()) {
		t.Fatalf("east %+v", east)
	}

	if err := h.PinRest("COMI"); err != nil {
		t.Fatal(err)
	}
	h.ApplyTrade(market.Trade{Exchange: "CASE", Symbol: "COMI", TS: same, Price: market.F(10), Size: market.F(3)})
	h.ApplyTrade(market.Trade{Exchange: "CASE", Symbol: "COMI", TS: same.Add(20 * time.Second), Price: market.F(12), Size: market.F(2)})
	mins := h.Bars("COMI", "1m")
	if len(mins) != 1 || mins[0].Open != 10 || mins[0].High != 12 || mins[0].Close != 12 || mins[0].Volume != 5 {
		t.Fatalf("minute %+v", mins)
	}
}

func TestDeadClientDoesNotPin(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20}, nil)
	c := &Client{Send: make(chan []byte, 1)}
	h.AddClient(c)
	h.DropClient(c)
	if err := h.PinClient(c, "COMI", nil); err != nil {
		t.Fatal(err)
	}
	if len(h.DetailSymbols()) != 0 {
		t.Fatal("dead client stayed pinned")
	}
}

func TestCloseWhenDoneUnblocksRead(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	ctx, cancel := context.WithCancel(context.Background())
	closeWhenDone(ctx, a)
	done := make(chan struct{})
	go func() {
		buf := make([]byte, 1)
		_, _ = a.Read(buf)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("read stayed open")
	}
}

func TestFullQuotePassLeavesRoomForATrade(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20}, nil)
	c := &Client{Send: make(chan []byte, ClientSendCap)}
	h.AddClient(c)
	if err := h.PinClient(c, "COMI", []string{"trades"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 400; i++ {
		h.ApplyQuote(market.Quote{
			Exchange: "CASE", Symbol: fmt.Sprintf("S%03d", i),
			Last: market.F(float64(i + 1)), UpdatedAt: time.Now(),
		})
	}
	h.publishOnce()
	h.ApplyTrade(market.Trade{Exchange: "CASE", Symbol: "COMI", Price: market.F(1), Size: market.F(1), TS: time.Now().UTC()})
	if len(c.Send) != 401 {
		t.Fatalf("queued %d, want 401", len(c.Send))
	}
}

func TestFullClientKeepsQuoteDirty(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20}, nil)
	full := &Client{Send: make(chan []byte, 1)}
	full.Send <- []byte("full")
	open := &Client{Send: make(chan []byte, 4)}
	h.AddClient(full)
	h.AddClient(open)
	h.ApplyQuote(market.Quote{Exchange: "CASE", Symbol: "COMI", Last: market.F(1), UpdatedAt: time.Now()})
	h.publishOnce()
	got := h.DirtyQuotes()
	if len(got) != 1 || got[0].Symbol != "COMI" {
		t.Fatalf("dirty %+v", got)
	}
	if len(open.Send) != 1 {
		t.Fatalf("open client got %d", len(open.Send))
	}
	if len(full.Send) != 1 {
		t.Fatal("full client received a quote")
	}
}

func TestCancelFlushesPendingTrades(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20}, nil)
	h.ApplyTrade(market.Trade{Exchange: "CASE", Symbol: "COMI", TS: time.Now().UTC(), Price: market.F(1), Size: market.F(1)})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.Run(ctx)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not finish the flush")
	}
	_, _, trades, _ := h.TakeFlush()
	if len(trades) != 0 {
		t.Fatalf("pending trades %d", len(trades))
	}
}

func TestTradeAddsToLoadedMinuteBar(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20}, nil)
	bucket := time.Now().UTC().Truncate(time.Minute)
	h.rememberMinuteBars([]market.Bar{{
		Exchange: "CASE", Symbol: "COMI", Interval: "1m", Bucket: bucket,
		Open: 1, High: 3, Low: 1, Close: 2, Volume: 1000,
	}})
	h.ApplyTrade(market.Trade{
		Exchange: "CASE", Symbol: "COMI", TS: bucket.Add(10 * time.Second),
		Price: market.F(4), Size: market.F(10),
	})
	bars := h.Bars("COMI", "1m")
	if len(bars) != 1 || bars[0].Volume != 1010 || bars[0].Open != 1 || bars[0].High != 4 {
		t.Fatalf("%+v", bars)
	}
}

func TestDropOldDailyBars(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20}, nil)
	old := time.Now().In(h.loc).Add(-48 * time.Hour)
	h.ApplyQuote(market.Quote{
		Exchange: "CASE", Symbol: "COMI", UpdatedAt: old,
		Open: market.F(1), High: market.F(1), Low: market.F(1), Last: market.F(1),
	})
	h.TakeFlush()
	h.ApplyQuote(market.Quote{
		Exchange: "CASE", Symbol: "EAST", UpdatedAt: time.Now(),
		Open: market.F(2), High: market.F(2), Low: market.F(2), Last: market.F(2),
	})
	h.TakeFlush()
	h.retain(context.Background())
	if len(h.Bars("COMI", "1d")) != 0 {
		t.Fatal("old daily bar stayed in memory")
	}
	if len(h.Bars("EAST", "1d")) != 1 {
		t.Fatal("today's daily bar was dropped")
	}
}

func TestDropOldMinuteBars(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20, MinuteRetention: time.Hour}, nil)
	old := time.Now().UTC().Add(-2 * time.Hour)
	h.ApplyTrade(market.Trade{Exchange: "CASE", Symbol: "COMI", TS: old, Price: market.F(1), Size: market.F(1)})
	h.ApplyTrade(market.Trade{Exchange: "CASE", Symbol: "COMI", TS: time.Now().UTC(), Price: market.F(2), Size: market.F(1)})
	h.retain(context.Background())
	bars := h.Bars("COMI", "1m")
	if len(bars) != 1 || bars[0].Close != 2 {
		t.Fatalf("%+v", bars)
	}
}

func TestPinCap(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 1}, nil)
	if err := h.PinRest("COMI"); err != nil {
		t.Fatal(err)
	}
	if err := h.PinRest("EAST"); err != ErrCap {
		t.Fatalf("got %v", err)
	}
	var enabled []string
	h.SetDetailFunc(func(ex, sym string, on bool) {
		if on {
			enabled = append(enabled, sym)
		}
	})
	if err := h.UnpinRest("COMI"); err != nil {
		t.Fatal(err)
	}
	if err := h.PinRest("EAST"); err != nil {
		t.Fatal(err)
	}
	if len(enabled) != 1 || enabled[0] != "EAST" {
		t.Fatalf("enabled %v", enabled)
	}
	if len(h.DetailSymbols()) != 1 {
		t.Fatalf("details %v", h.DetailSymbols())
	}
}

func TestStaleContentLeavesBackfill(t *testing.T) {
	h := New(config.Config{Exchange: "CASE"}, nil)
	h.mu.Lock()
	h.contentGen = 2
	h.backfill = "connected"
	h.mu.Unlock()
	h.setBackfill(1, "unavailable: old")
	if h.Status().Backfill != "connected" {
		t.Fatal(h.Status().Backfill)
	}
	h.setBackfill(2, "unavailable: dial")
	if h.Status().Backfill != "unavailable: dial" {
		t.Fatal(h.Status().Backfill)
	}
}

func TestRequeueTradesDropsOldest(t *testing.T) {
	h := New(config.Config{Exchange: "CASE"}, nil)
	rows := make([]market.Trade, maxPendingTrades+3)
	for i := range rows {
		n := int64(i)
		rows[i].Seq = &n
	}
	h.requeueTrades(rows)
	if len(h.pendingTr) != maxPendingTrades || h.pendingTr[0].Seq == nil || *h.pendingTr[0].Seq != 3 {
		t.Fatalf("kept %d first %v", len(h.pendingTr), h.pendingTr[0].Seq)
	}
}
