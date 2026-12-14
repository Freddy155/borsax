package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"borsax/internal/config"
	"borsax/internal/market"
)

type fakeSender struct {
	n int
}

func (f *fakeSender) Send(ctx context.Context, to, subject, body string) error {
	f.n++
	return nil
}

func TestAlertCooldown(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20, AlertCooldown: 15 * time.Minute}, nil)
	sender := &fakeSender{}
	h.SetSender(sender)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.alertLoop(ctx)

	if _, err := h.AddRule(context.Background(), market.AlertRule{Symbol: "COMI", Kind: "price_above", Threshold: 10, Email: "a@b.c"}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 4, 9, 0, 0, 0, time.UTC)
	h.ApplyQuote(market.Quote{Exchange: "CASE", Symbol: "COMI", Last: market.F(11), UpdatedAt: now})
	h.ApplyQuote(market.Quote{Exchange: "CASE", Symbol: "COMI", Last: market.F(12), UpdatedAt: now.Add(time.Minute)})
	deadline := time.Now().Add(time.Second)
	for sender.n < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if sender.n != 1 {
		t.Fatalf("sends %d", sender.n)
	}
	time.Sleep(30 * time.Millisecond)
	if sender.n != 1 {
		t.Fatalf("second send %d", sender.n)
	}
}

func TestAlertQueuesWhenProcessMailIsOff(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20, AlertCooldown: 15 * time.Minute}, nil)
	if _, err := h.AddRule(context.Background(), market.AlertRule{Symbol: "COMI", Kind: "price_above", Threshold: 10, Email: "a@b.c"}); err != nil {
		t.Fatal(err)
	}
	h.ApplyQuote(market.Quote{Exchange: "CASE", Symbol: "COMI", Last: market.F(11), UpdatedAt: time.Now()})
	rules := h.Rules()
	if len(rules) != 1 || rules[0].LastSent.IsZero() {
		t.Fatal("rule was not queued")
	}
}

func TestRulesEmptyJSON(t *testing.T) {
	h := New(config.Config{Exchange: "CASE"}, nil)
	raw, err := json.Marshal(h.Rules())
	if err != nil || string(raw) != "[]" {
		t.Fatalf("%s %v", raw, err)
	}
}

type failSender struct{}

func (failSender) Send(ctx context.Context, to, subject, body string) error {
	return errors.New("nope")
}

func TestAlertRetriesAfterSendFailure(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20, AlertCooldown: 15 * time.Minute}, nil)
	h.SetSender(failSender{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.alertLoop(ctx)
	if _, err := h.AddRule(context.Background(), market.AlertRule{Symbol: "COMI", Kind: "price_above", Threshold: 10, Email: "a@b.c"}); err != nil {
		t.Fatal(err)
	}
	h.ApplyQuote(market.Quote{Exchange: "CASE", Symbol: "COMI", Last: market.F(11), UpdatedAt: time.Now()})
	deadline := time.Now().Add(time.Second)
	for {
		rules := h.Rules()
		if len(rules) == 1 && rules[0].LastSent.IsZero() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("failed send left last_sent set")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAlertQueueFull(t *testing.T) {
	h := New(config.Config{Exchange: "CASE", MaxDetail: 20}, nil)
	h.SetSender(&fakeSender{})
	for i := 0; i < 33; i++ {
		if _, err := h.AddRule(context.Background(), market.AlertRule{Symbol: "COMI", Kind: "price_above", Threshold: 1, Email: "a@b.c"}); err != nil {
			t.Fatal(err)
		}
	}
	h.ApplyQuote(market.Quote{Exchange: "CASE", Symbol: "COMI", Last: market.F(2), UpdatedAt: time.Now()})
	waiting := 0
	for _, rule := range h.Rules() {
		if rule.LastSent.IsZero() {
			waiting++
		}
	}
	if waiting != 1 {
		t.Fatalf("unsent %d", waiting)
	}
}
