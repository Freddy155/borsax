package market

import "time"

type Quote struct {
	Key       string    `json:"key,omitempty"`
	Exchange  string    `json:"exchange"`
	Symbol    string    `json:"symbol"`
	Name      string    `json:"description,omitempty"`
	Last      *float64  `json:"last"`
	Bid       *float64  `json:"bid"`
	Ask       *float64  `json:"ask"`
	BidQty    *float64  `json:"bid_qty"`
	AskQty    *float64  `json:"ask_qty"`
	LastQty   *float64  `json:"last_qty"`
	Change    *float64  `json:"change"`
	PctChange *float64  `json:"pct_change"`
	Volume    *float64  `json:"volume"`
	Trades    *float64  `json:"trades,omitempty"`
	High      *float64  `json:"high"`
	Low       *float64  `json:"low"`
	Open      *float64  `json:"open"`
	Close     *float64  `json:"close"`
	UpdatedAt time.Time `json:"ts"`
}

func (q Quote) ID() string {
	if q.Key != "" {
		return q.Key
	}
	return q.Exchange + "~" + q.Symbol
}

func MergeQuote(dst, src *Quote) {
	dst.Exchange = src.Exchange
	dst.Symbol = src.Symbol
	if src.Name != "" {
		dst.Name = src.Name
	}
	set := func(d **float64, s *float64) {
		if s != nil {
			v := *s
			*d = &v
		}
	}
	set(&dst.Last, src.Last)
	set(&dst.Bid, src.Bid)
	set(&dst.Ask, src.Ask)
	set(&dst.BidQty, src.BidQty)
	set(&dst.AskQty, src.AskQty)
	set(&dst.LastQty, src.LastQty)
	set(&dst.Change, src.Change)
	set(&dst.PctChange, src.PctChange)
	set(&dst.Volume, src.Volume)
	set(&dst.Trades, src.Trades)
	set(&dst.High, src.High)
	set(&dst.Low, src.Low)
	set(&dst.Open, src.Open)
	set(&dst.Close, src.Close)
	if !src.UpdatedAt.IsZero() {
		dst.UpdatedAt = src.UpdatedAt
	}
}

type Instrument struct {
	Exchange  string            `json:"exchange"`
	Symbol    string            `json:"symbol"`
	Name      string            `json:"name"`
	Kind      string            `json:"kind,omitempty"`
	Meta      map[string]string `json:"meta,omitempty"`
	UpdatedAt time.Time         `json:"updated_at"`
}

func (i Instrument) Key() string { return i.Exchange + "~" + i.Symbol }

type Level struct {
	BidPrice *float64 `json:"bid_price"`
	BidQty   *float64 `json:"bid_qty"`
	AskPrice *float64 `json:"ask_price"`
	AskQty   *float64 `json:"ask_qty"`
}

type Book struct {
	Exchange  string    `json:"exchange"`
	Symbol    string    `json:"symbol"`
	Levels    []Level   `json:"levels"`
	UpdatedAt time.Time `json:"ts"`
}

func (b Book) Key() string { return b.Exchange + "~" + b.Symbol }

type Trade struct {
	Exchange string    `json:"exchange"`
	Symbol   string    `json:"symbol"`
	TS       time.Time `json:"ts"`
	Price    *float64  `json:"price"`
	Size     *float64  `json:"size"`
	Side     string    `json:"side,omitempty"`
	Seq      *int64    `json:"seq,omitempty"`
	FeedTime string    `json:"feed_time,omitempty"`
}

func (t Trade) Key() string { return t.Exchange + "~" + t.Symbol }

type Bar struct {
	Exchange string    `json:"exchange"`
	Symbol   string    `json:"symbol"`
	Interval string    `json:"interval"`
	Bucket   time.Time `json:"bucket"`
	Open     float64   `json:"open"`
	High     float64   `json:"high"`
	Low      float64   `json:"low"`
	Close    float64   `json:"close"`
	Volume   float64   `json:"volume"`
}

func (b Bar) Key() string { return b.Exchange + "~" + b.Symbol }

func F(v float64) *float64 { return &v }
