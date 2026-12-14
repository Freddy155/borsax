package market

import "time"

type AlertRule struct {
	ID        int64     `json:"id"`
	Exchange  string    `json:"exchange"`
	Symbol    string    `json:"symbol"`
	Kind      string    `json:"kind"`
	Threshold float64   `json:"threshold"`
	Email     string    `json:"email"`
	Cooldown  int       `json:"cooldown_seconds"`
	LastSent  time.Time `json:"last_sent,omitempty"`
	Enabled   bool      `json:"enabled"`
}

func (r AlertRule) Key() string { return r.Exchange + "~" + r.Symbol }
