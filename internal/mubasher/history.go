package mubasher

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"borsax/internal/market"
)

// SymbolOHLCBacklog is the content-socket request the Pro client sends for
// one symbol's OHLC history (PriceRequestComposer.GetSymbolOHLCBacklogRequest).
// It is not the HTTP /backlog used for the symbol master. The response is a
// binary frame on a second Phoenix content connection. Callers must not treat
// this string as something the quote socket understands.
func SymbolOHLCBacklog(token, exchange, symbol string) string {
	return fmt.Sprintf("-43%c%s%c%s~%s%c3%c1\n", FS, token, FS, exchange, symbol, FS, FS)
}

// SymbolHistory is GetSymbolHistoryRequest: daily bars, page 0, page size -1.
// Dates are yyyyMMddHHmmss. The token is echoed on the reply and must carry exchange~symbol.
func SymbolHistory(token, exchange, symbol, start, end string) string {
	key := exchange
	if symbol != "" {
		key = exchange + "~" + symbol
	}
	return fmt.Sprintf("-44%c%s%c%s%c5%c%s%c%s%c0%c-1\n", FS, token, FS, key, FS, FS, start, FS, end, FS, FS)
}

// ParseOHLCFrame turns a content-socket payload into daily bars.
// Message 44 is a request token, then a gzip JSON HIST table
// (PhoenixContentFrameAnalyzer + ProcessSymbolHistoryResponse).
// Field 640 is days since 1970-01-01. The bucket is that UTC date; the hub
// rebases it onto the exchange calendar.
func ParseOHLCFrame(msgType byte, body []byte) ([]market.Bar, bool) {
	if msgType != 44 || len(body) == 0 {
		return nil, false
	}
	cut := bytes.IndexByte(body, FS)
	if cut <= 0 || cut+1 >= len(body) {
		return nil, false
	}
	exchange, symbol, ok := symbolFromToken(string(body[:cut]))
	if !ok {
		return nil, false
	}
	raw, ok := inflateContent(body[cut+1:])
	if !ok {
		return nil, false
	}
	root, err := mixRoot(raw)
	if err != nil {
		return nil, false
	}
	header := PipeHeader(root, "HIST")
	rows := PipeRows(root, "HIST")
	if len(header) == 0 || len(rows) == 0 {
		return nil, false
	}
	bars := make([]market.Bar, 0, len(rows))
	for _, row := range rows {
		fields := ZipPipeRow(header, row)
		days, err := strconv.ParseInt(strings.TrimSpace(fields["640"]), 10, 64)
		if err != nil || days <= 0 {
			continue
		}
		bars = append(bars, market.Bar{
			Exchange: exchange,
			Symbol:   symbol,
			Interval: "1d",
			Bucket:   time.Unix(days*86400, 0).UTC(),
			Open:     atof(fields["33"]),
			High:     atof(fields["30"]),
			Low:      atof(fields["31"]),
			Close:    atof(fields["32"]),
			Volume:   atof(fields["38"]),
		})
	}
	if len(bars) == 0 {
		return nil, false
	}
	return bars, true
}

func symbolFromToken(token string) (string, string, bool) {
	parts := strings.Split(token, "~")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return strings.ToUpper(parts[0]), strings.ToUpper(parts[1]), true
}

func inflateContent(payload []byte) ([]byte, bool) {
	if len(payload) >= 2 && payload[0] == 0x1f && payload[1] == 0x8b {
		r, err := gzip.NewReader(bytes.NewReader(payload))
		if err != nil {
			return nil, false
		}
		defer r.Close()
		out, err := io.ReadAll(io.LimitReader(r, 32<<20))
		if err != nil {
			return nil, false
		}
		return out, true
	}
	if len(payload) > 0 && payload[0] == '{' {
		return payload, true
	}
	return nil, false
}

func atof(v string) float64 {
	n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return 0
	}
	return n
}
