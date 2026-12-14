package market

import "time"

// Portfolio is one Mubasher security account and the holdings last imported for it.
type Portfolio struct {
	Account    string
	Status     string
	Raw        map[string]string
	ImportedAt time.Time
	Holdings   []Holding
}

// Holding is one open position. MarketPrice is the broker price from the import.
type Holding struct {
	Exchange    string
	Symbol      string
	Description string
	Quantity    float64
	AvgCost     float64
	LotSize     int
	MarketPrice *float64
}

// StatementLine is one frozen row of a holdings statement.
type StatementLine struct {
	Exchange    string   `json:"exchange"`
	Symbol      string   `json:"symbol"`
	Description string   `json:"description"`
	Quantity    float64  `json:"quantity"`
	AvgCost     float64  `json:"avg_cost"`
	Last        *float64 `json:"last,omitempty"`
	MarketValue *float64 `json:"market_value,omitempty"`
	Cost        float64  `json:"cost"`
	Unrealized  *float64 `json:"unrealized,omitempty"`
	Weight      *float64 `json:"weight,omitempty"`
}

// StatementTotals are the summed cost, market value, and unrealized P&L.
type StatementTotals struct {
	Cost        float64  `json:"cost"`
	MarketValue *float64 `json:"market_value,omitempty"`
	Unrealized  *float64 `json:"unrealized,omitempty"`
}

// ValueHoldings prices each position with last when it is set, otherwise the broker price.
// Cost is quantity × lot size × average cost. Weight is that row's market value over the book.
// The profit total is omitted when any row has no price, so it cannot ignore that cost.
func ValueHoldings(rows []Holding, last func(exchange, symbol string) *float64) ([]StatementLine, StatementTotals) {
	lines := make([]StatementLine, len(rows))
	var totals StatementTotals
	var valued, unrealized float64
	hasValue := false
	pricedAll := true
	for i, row := range rows {
		lot := row.LotSize
		if lot < 1 {
			lot = 1
		}
		shares := row.Quantity * float64(lot)
		line := StatementLine{
			Exchange:    row.Exchange,
			Symbol:      row.Symbol,
			Description: row.Description,
			Quantity:    row.Quantity,
			AvgCost:     row.AvgCost,
			Cost:        shares * row.AvgCost,
		}
		price := last(row.Exchange, row.Symbol)
		if price == nil {
			price = row.MarketPrice
		}
		if price != nil {
			p := *price
			value := shares * p
			gain := value - line.Cost
			line.Last = &p
			line.MarketValue = &value
			line.Unrealized = &gain
			valued += value
			unrealized += gain
			hasValue = true
		} else {
			pricedAll = false
		}
		totals.Cost += line.Cost
		lines[i] = line
	}
	if hasValue && valued > 0 {
		totals.MarketValue = &valued
		if pricedAll {
			totals.Unrealized = &unrealized
		}
		for i := range lines {
			if lines[i].MarketValue == nil {
				continue
			}
			weight := *lines[i].MarketValue / valued * 100
			lines[i].Weight = &weight
		}
	}
	return lines, totals
}
