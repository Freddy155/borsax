package market

import "testing"

func TestValueHoldings(t *testing.T) {
	rows := []Holding{
		{Exchange: "CASE", Symbol: "COMI", Description: "CIB", Quantity: 10, AvgCost: 5, LotSize: 1},
		{Exchange: "CASE", Symbol: "EAST", Description: "Eastern", Quantity: 2, AvgCost: 4, LotSize: 1, MarketPrice: F(3)},
	}
	lines, totals := ValueHoldings(rows, func(exchange, symbol string) *float64 {
		if symbol == "COMI" {
			return F(8)
		}
		return nil
	})
	if len(lines) != 2 {
		t.Fatalf("lines %d", len(lines))
	}
	if lines[0].Cost != 50 || lines[0].Last == nil || *lines[0].Last != 8 || lines[0].MarketValue == nil || *lines[0].MarketValue != 80 {
		t.Fatalf("comi %+v", lines[0])
	}
	if lines[0].Unrealized == nil || *lines[0].Unrealized != 30 {
		t.Fatalf("pnl %+v", lines[0].Unrealized)
	}
	if lines[1].Last == nil || *lines[1].Last != 3 || lines[1].MarketValue == nil || *lines[1].MarketValue != 6 {
		t.Fatalf("broker price %+v", lines[1])
	}
	if totals.Cost != 58 || totals.MarketValue == nil || *totals.MarketValue != 86 {
		t.Fatalf("totals %+v", totals)
	}
	if lines[0].Weight == nil || *lines[0].Weight < 93 || *lines[0].Weight > 93.1 {
		t.Fatalf("weight %+v", lines[0].Weight)
	}
	if totals.Unrealized == nil || *totals.Unrealized != 28 {
		t.Fatalf("pnl total %+v", totals.Unrealized)
	}
}

func TestUnpricedRowOmitsProfitTotal(t *testing.T) {
	rows := []Holding{
		{Exchange: "CASE", Symbol: "COMI", Quantity: 10, AvgCost: 5, LotSize: 1},
		{Exchange: "CASE", Symbol: "GAP", Quantity: 4, AvgCost: 10, LotSize: 1},
	}
	_, totals := ValueHoldings(rows, func(exchange, symbol string) *float64 {
		if symbol == "COMI" {
			return F(8)
		}
		return nil
	})
	if totals.Cost != 90 || totals.MarketValue == nil || *totals.MarketValue != 80 || totals.Unrealized != nil {
		t.Fatalf("%+v", totals)
	}
}
