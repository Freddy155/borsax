package mubasher

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"borsax/internal/market"
)

const (
	FS  byte = 0x1C
	HS  byte = 0x1E
	STX      = 0x02

	MsgQuote     = 10
	MsgQuoteAdv  = 101
	MsgTrades    = 20
	MsgTradesAdv = 102
	MsgDepth     = 25
	MsgDepthAdv  = 103

	AuthVersion          = 100
	ProductType          = 18
	ProductSubtype       = 1
	SSOEnabled           = 1
	CompressionSupported = 1
)

type Endpoint struct {
	Host     string
	Port     int
	SSO      string
	Hostname string
}

func ParseSVRInf(svrInf, fallbackSSO string) (Endpoint, error) {
	primary := strings.Split(svrInf, "|")[0]
	parts := strings.Split(primary, ",")
	if len(parts) >= 6 {
		host, port := splitHostPort(parts[1])
		sso := parts[4]
		if sso == "" {
			sso = fallbackSSO
		}
		hostname := parts[1]
		if i := strings.Index(hostname, ":"); i >= 0 {
			hostname = hostname[:i]
		}
		return Endpoint{Host: host, Port: port, SSO: sso, Hostname: hostname}, nil
	}
	if len(parts) >= 5 {
		port, err := strconv.Atoi(parts[2])
		if err != nil {
			return Endpoint{}, fmt.Errorf("svr port: %w", err)
		}
		sso := fallbackSSO
		if len(parts) > 4 && parts[4] != "" {
			sso = parts[4]
		}
		return Endpoint{Host: parts[1], Port: port, SSO: sso, Hostname: parts[1]}, nil
	}
	return Endpoint{}, fmt.Errorf("invalid SVR_INF %q", svrInf)
}

// ContentEndpoint is the Phoenix content socket.
// With ADV_PRICE_SERVER_LIST the Pro client uses the second host:port of the
// first comma-separated entry (realtime~content). A later SVR_INF segment is
// the next choice. Otherwise the content socket is the realtime host.
func ContentEndpoint(adv, svrInf string, realtime Endpoint) Endpoint {
	if ep, ok := contentFromAdv(adv); ok {
		return ep
	}
	if ep, ok := ParseContentEndpoint(svrInf); ok {
		return ep
	}
	return Endpoint{Host: realtime.Host, Port: realtime.Port, Hostname: realtime.Hostname}
}

func contentFromAdv(adv string) (Endpoint, bool) {
	entries := strings.Split(adv, ",")
	if len(entries) < 2 {
		return Endpoint{}, false
	}
	parts := strings.Split(entries[0], "~")
	if len(parts) < 2 {
		return Endpoint{}, false
	}
	host, port := splitHostPort(strings.TrimSpace(parts[1]))
	if host == "" || port <= 0 || strings.Contains(host, " ") {
		return Endpoint{}, false
	}
	return Endpoint{Host: host, Port: port, Hostname: host}, true
}

// ParseContentEndpoint returns a later SVR_INF segment that looks like host:port.
// The first segment is the realtime server.
func ParseContentEndpoint(svrInf string) (Endpoint, bool) {
	parts := strings.Split(svrInf, "|")
	if len(parts) < 2 {
		return Endpoint{}, false
	}
	for _, seg := range parts[1:] {
		for _, field := range strings.Split(seg, ",") {
			host, port := splitHostPort(strings.TrimSpace(field))
			if host == "" || port <= 0 || strings.Contains(host, " ") {
				continue
			}
			return Endpoint{Host: host, Port: port, Hostname: host}, true
		}
	}
	return Endpoint{}, false
}

func splitHostPort(value string) (string, int) {
	if i := strings.LastIndex(value, ":"); i >= 0 {
		port, err := strconv.Atoi(value[i+1:])
		if err == nil {
			return value[:i], port
		}
	}
	return value, 0
}

func BuildRealtimeAuth(sso, userID, exchange, pricePassword, sessionID string) string {
	if sessionID == "" {
		sessionID = "*"
	}
	fs := string(FS)
	stx := string(rune(STX))
	parts := []string{
		fmt.Sprintf("150%s%d%s", stx, AuthVersion, fs),
		fmt.Sprintf("4%s%s%s", stx, exchange, fs),
		fmt.Sprintf("20%s%s%s", stx, sso, fs),
		fmt.Sprintf("19%s%s%s", stx, userID, fs),
		fmt.Sprintf("21%s%s%s", stx, PhoenixEncrypt(pricePassword), fs),
		fmt.Sprintf("22%s%s%s", stx, sessionID, fs),
		fmt.Sprintf("26%s%s%s", stx, LanguageID, fs),
		fmt.Sprintf("24%s%d%s", stx, ProductType, fs),
		fmt.Sprintf("1000%s%d%s", stx, ProductSubtype, fs),
		fmt.Sprintf("9%s%d%s", stx, SSOEnabled, fs),
		fmt.Sprintf("103%s%d%s", stx, CompressionSupported, fs),
		fmt.Sprintf("134%s%s%s", stx, sso, fs),
		fmt.Sprintf("25%sDarwin|0|0|en-US|N/A|0|N/A|0%s", stx, fs),
		"\n",
	}
	return strings.Join(parts, "")
}

// BuildContentAuth is PhoenixSocketConnection.GetContentAuthenticationString.
// Field 22 starts as "*", field 20 is the login name, and field 134 is the trade SSO.
func BuildContentAuth(sessionID, loginName, userID, sso string) string {
	if sessionID == "" {
		sessionID = "*"
	}
	fs := string(FS)
	stx := string(rune(STX))
	msg := fmt.Sprintf("150%s%d%s22%s%s%s24%s%d%s1000%s%d%s9%s%d%s103%s%d%s132%s0%s20%s%s%s19%s%s",
		stx, AuthVersion, fs,
		stx, sessionID, fs,
		stx, ProductType, fs,
		stx, ProductSubtype, fs,
		stx, SSOEnabled, fs,
		stx, CompressionSupported, fs,
		stx, fs,
		stx, loginName, fs,
		stx, userID,
	)
	if sso != "" {
		msg += fmt.Sprintf("%s134%s%s", fs, stx, sso)
	}
	return msg + "\n"
}

func ParseAuthResponse(raw string) map[int]string {
	fields := map[int]string{}
	for _, chunk := range strings.Split(raw, string(FS)) {
		if chunk == "" || !strings.Contains(chunk, string(rune(STX))) {
			continue
		}
		key, value, _ := strings.Cut(chunk, string(rune(STX)))
		n, err := strconv.Atoi(key)
		if err != nil {
			continue
		}
		fields[n] = value
	}
	return fields
}

func SubscribeMessage(msgType int, exchange, symbol string, enable bool) string {
	action := "1"
	if !enable {
		action = "0"
	}
	return fmt.Sprintf("%s%c%d%c%s~%s\n", action, FS, msgType, FS, exchange, symbol)
}

func ParseSymbolFields(payload []byte) (string, string, map[int]string) {
	fields := map[int]string{}
	var exchange, symbol string
	pos := 0
	for pos+2 <= len(payload) {
		tag, value, next, ok := nextField(payload, pos)
		if !ok {
			break
		}
		pos = next
		if tag == 4 {
			exchange = value
		} else if tag == 3 {
			symbol = value
		}
		fields[tag] = value
	}
	return exchange, symbol, fields
}

func nextField(payload []byte, pos int) (int, string, int, bool) {
	if pos+2 > len(payload) {
		return 0, "", pos, false
	}
	tag := int(payload[pos])<<8 | int(payload[pos+1])
	pos += 2
	end := pos
	for end < len(payload) && payload[end] != FS && payload[end] != HS {
		end++
	}
	value := string(payload[pos:end])
	next := end + 1
	if end >= len(payload) {
		next = end
	}
	return tag, value, next, true
}

func parseFloat(v string) *float64 {
	if v == "" || strings.EqualFold(v, "NULL") {
		return nil
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return nil
	}
	return &n
}

func firstFloat(fields map[int]string, tags ...int) *float64 {
	for _, tag := range tags {
		raw, ok := fields[tag]
		if !ok {
			continue
		}
		if n := parseFloat(raw); n != nil {
			return n
		}
	}
	return nil
}

func FieldsToQuote(exchange, symbol string, fields map[int]string) market.Quote {
	return market.Quote{
		Exchange:  exchange,
		Symbol:    symbol,
		Last:      parseFloat(fields[55]),
		Ask:       parseFloat(fields[10]),
		AskQty:    parseFloat(fields[11]),
		Bid:       parseFloat(fields[12]),
		BidQty:    parseFloat(fields[13]),
		LastQty:   firstFloat(fields, 56, 28321),
		Change:    parseFloat(fields[34]),
		PctChange: parseFloat(fields[35]),
		Volume:    parseFloat(fields[38]),
		Trades:    parseFloat(fields[37]),
		High:      parseFloat(fields[30]),
		Low:       parseFloat(fields[31]),
		Open:      parseFloat(fields[33]),
		Close:     parseFloat(fields[32]),
	}
}

func ParseDepth(payload []byte) (string, string, []market.Level) {
	exchange, symbol, _ := ParseSymbolFields(payload)
	if exchange == "" || symbol == "" {
		return "", "", nil
	}
	side := -1
	levelIdx := -1
	levels := map[int]*market.Level{}
	pos := 0
	for pos+2 <= len(payload) {
		tag, value, next, ok := nextField(payload, pos)
		if !ok {
			break
		}
		pos = next
		switch tag {
		case 227:
			side = parseInt(value, -1)
		case 228:
			levelIdx = parseInt(value, -1)
			if levelIdx >= 0 {
				if levels[levelIdx] == nil {
					levels[levelIdx] = &market.Level{}
				}
			}
		case 224:
			if levelIdx < 0 {
				continue
			}
			lv := levels[levelIdx]
			if lv == nil {
				lv = &market.Level{}
				levels[levelIdx] = lv
			}
			price := parseFloat(value)
			if side == 0 {
				lv.BidPrice = price
			} else if side == 1 {
				lv.AskPrice = price
			}
		case 225, 28323:
			if levelIdx < 0 {
				continue
			}
			lv := levels[levelIdx]
			if lv == nil {
				lv = &market.Level{}
				levels[levelIdx] = lv
			}
			qty := parseFloat(value)
			if qty == nil || *qty <= 0 {
				if side == 0 {
					lv.BidQty = nil
					lv.BidPrice = nil
				} else if side == 1 {
					lv.AskQty = nil
					lv.AskPrice = nil
				}
			} else if side == 0 {
				lv.BidQty = qty
			} else if side == 1 {
				lv.AskQty = qty
			}
		}
	}
	max := -1
	for i := range levels {
		if i > max {
			max = i
		}
	}
	var ordered []market.Level
	for i := 0; i <= max; i++ {
		lv := levels[i]
		if lv == nil || !levelHasData(*lv) {
			continue
		}
		ordered = append(ordered, *lv)
	}
	return exchange, symbol, ordered
}

func levelHasData(lv market.Level) bool {
	for _, v := range []*float64{lv.BidPrice, lv.BidQty, lv.AskPrice, lv.AskQty} {
		if v != nil && *v > 0 {
			return true
		}
	}
	return false
}

func ParseTrade(payload []byte, now time.Time) (market.Trade, bool) {
	exchange, symbol, fields := ParseSymbolFields(payload)
	if exchange == "" || symbol == "" {
		return market.Trade{}, false
	}
	sideRaw := fields[67]
	side := ""
	if sideRaw == "1" {
		side = "B"
	} else if sideRaw != "" {
		side = "S"
	}
	var seq *int64
	if raw, ok := fields[54]; ok && raw != "" {
		n := int64(parseInt(raw, -1))
		seq = &n
	}
	return market.Trade{
		Exchange: exchange,
		Symbol:   symbol,
		TS:       parseFeedTime(fields[53], now).UTC(),
		Price:    parseFloat(fields[55]),
		Size:     firstFloat(fields, 56, 28325),
		Side:     side,
		Seq:      seq,
		FeedTime: fields[53],
	}, true
}

// shortcut: an unrecognized field 53 keeps the arrival time, once a captured print shows a new layout.
func parseFeedTime(raw string, now time.Time) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return now
	}
	loc := now.Location()
	layouts := []struct {
		layout string
		n      int
		clock  bool
	}{
		{"2006-01-02 15:04:05", 19, false},
		{"2006-01-02T15:04:05", 19, false},
		{"2006/01/02 15:04:05", 19, false},
		{"20060102150405", 14, false},
		{"02/01/2006 15:04:05", 19, false},
		{"15:04:05", 8, true},
		{"15:04", 5, true},
	}
	for _, item := range layouts {
		sample := raw
		if len(sample) > item.n {
			sample = sample[:item.n]
		}
		parsed, err := time.ParseInLocation(item.layout, sample, loc)
		if err != nil {
			continue
		}
		if item.clock {
			year, month, day := now.In(loc).Date()
			parsed = time.Date(year, month, day, parsed.Hour(), parsed.Minute(), parsed.Second(), 0, loc)
		}
		return parsed
	}
	return now
}

func parseInt(v string, fallback int) int {
	if v == "" {
		return fallback
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fallback
	}
	return int(n)
}

func ReadLine(r *bufio.Reader) (string, error) {
	var b []byte
	for {
		c, err := r.ReadByte()
		if err != nil {
			if err == io.EOF && len(b) > 0 {
				return string(b), nil
			}
			return "", err
		}
		if c == '\n' || c == 0 {
			return string(b), nil
		}
		b = append(b, c)
		if len(b) > 4<<20 {
			return "", fmt.Errorf("line too long")
		}
	}
}

func ReadFrame(r *bufio.Reader) (byte, []byte, error) {
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return 0, nil, err
	}
	// Content history frames are larger than a signed int16. The header is a 16-bit length.
	length := int(binary.BigEndian.Uint16(hdr))
	if length == 0 {
		return 0, nil, nil
	}
	if length > 8<<20 {
		return 0, nil, fmt.Errorf("frame length %d", length)
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return buf[0], buf[1:], nil
}

// ReadContentFrame is the content socket framing: a 4-byte big-endian length,
// then the payload. The price socket uses a 2-byte length.
func ReadContentFrame(r *bufio.Reader) (byte, []byte, error) {
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return 0, nil, err
	}
	length := int(binary.BigEndian.Uint32(hdr))
	if length == 0 {
		return 0, nil, nil
	}
	if length > 8<<20 {
		return 0, nil, fmt.Errorf("frame length %d", length)
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return buf[0], buf[1:], nil
}
