package mubasher

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"borsax/internal/market"
)

// TradeConn is the MIX login socket. It stays open for the price session so a
// holdings pull does not log in again.
type TradeConn struct {
	conn net.Conn
	r    *bufio.Reader
	mu   sync.Mutex
	Session
	Accounts []market.Portfolio
}

// BuildPortfolioRequest is the MIX holdings pull for one security account.
func BuildPortfolioRequest(secAcc, sessionID, userID, requestID string) string {
	header := []pair{
		{"VER", JSONVersion},
		{"CL_VER", ClientVersion},
		{"CHNL_ID", ChannelID},
		{"MSG_GRP", 3},
		{"MSG_TYP", 2},
		{"LANG_ID", LanguageID},
		{"COMPRSSN", 1},
		{"CL_IP", "0.0.0.0"},
		{"SESN_ID", sessionID},
		{"USR_ID", userID},
		{"CL_REQ_ID", requestID},
	}
	body := []pair{{"SEC_ACC_NUM", secAcc}}
	return `{"HED": {` + mixBlock(header) + `}, "DAT": {` + mixBlock(body) + "}}\n"
}

// ParseAccounts reads PORTFLS from a login body.
func ParseAccounts(body map[string]any) []market.Portfolio {
	var items []map[string]string
	switch raw := body["PORTFLS"].(type) {
	case map[string]any:
		items = []map[string]string{stringMap(raw)}
	case []any:
		for _, item := range raw {
			child, ok := item.(map[string]any)
			if !ok {
				continue
			}
			items = append(items, stringMap(child))
		}
	}
	out := make([]market.Portfolio, 0, len(items))
	for _, flat := range items {
		number := strings.TrimSpace(flat["SEC_ACC_NUM"])
		if number == "" {
			continue
		}
		out = append(out, market.Portfolio{
			Account: number,
			Status:  flat["SEC_ACC_STS"],
			Raw:     flat,
		})
	}
	return out
}

// ParseHoldings reads PORTFL_HDR and PORTFL_CNTNT. A zero quantity is not a holding.
// A missing header or a row whose field count differs from the header is an error:
// saving that reply would delete positions that may still be held.
func ParseHoldings(body map[string]any) ([]market.Holding, error) {
	header := splitHeader(asString(body["PORTFL_HDR"]))
	if len(header) == 0 {
		return nil, fmt.Errorf("portfolio header missing")
	}
	out := []market.Holding{}
	for _, row := range stringList(body["PORTFL_CNTNT"]) {
		parts := strings.Split(row, "|")
		if len(parts) != len(header) {
			return nil, fmt.Errorf("portfolio row has %d fields, header has %d", len(parts), len(header))
		}
		fields := make(map[string]string, len(header))
		for i, name := range header {
			fields[name] = parts[i]
		}
		holding, ok := holdingFrom(fields)
		if !ok {
			continue
		}
		out = append(out, holding)
	}
	return out, nil
}

func holdingFrom(fields map[string]string) (market.Holding, bool) {
	exchange := strings.ToUpper(strings.TrimSpace(fields["EXG"]))
	symbol := strings.ToUpper(strings.TrimSpace(fields["SYMBOL"]))
	qty := parseFloat(strings.TrimSpace(fields["QTY"]))
	if exchange == "" || symbol == "" || qty == nil || *qty == 0 {
		return market.Holding{}, false
	}
	description := strings.TrimSpace(fields["SYM_SRT_DESC"])
	if description == "" {
		description = strings.TrimSpace(fields["SYMBOL_DESCRIPTION"])
	}
	if description == "" {
		description = symbol
	}
	lot := 1
	if n := parseFloat(strings.TrimSpace(fields["LOT_SIZE"])); n != nil && *n >= 1 {
		lot = int(*n)
	}
	avg := 0.0
	if n := parseFloat(strings.TrimSpace(fields["AVG_CST"])); n != nil {
		avg = *n
	}
	return market.Holding{
		Exchange:    exchange,
		Symbol:      symbol,
		Description: description,
		Quantity:    *qty,
		AvgCost:     avg,
		LotSize:     lot,
		MarketPrice: parseFloat(strings.TrimSpace(fields["MKT_PRI"])),
	}, true
}

// FetchBooks asks the open login socket for every security account.
// A second login is not opened: that would drop the price session.
func (t *TradeConn) FetchBooks() ([]market.Portfolio, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn == nil {
		return nil, fmt.Errorf("trade connection closed")
	}
	defer func() { _ = t.conn.SetDeadline(time.Time{}) }()
	out := make([]market.Portfolio, 0, len(t.Accounts))
	for _, account := range t.Accounts {
		if err := t.conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
			return nil, err
		}
		requestID := newRequestID()
		request := BuildPortfolioRequest(account.Account, t.SessionID, t.UserID, requestID)
		if _, err := t.conn.Write([]byte(request)); err != nil {
			return nil, err
		}
		// The login socket stays open, so the next line may be some other inquiry frame.
		msg, err := t.readPortfolio(requestID, time.Now().Add(20*time.Second))
		if err != nil {
			return nil, err
		}
		if asInt(msg.Header["RES_STS"]) == 0 && msg.Header["RES_STS"] != nil {
			reason := asString(msg.Header["RES_REASN"])
			if reason == "" {
				reason = asString(msg.Header["ERR_CODE"])
			}
			return nil, fmt.Errorf("portfolio request rejected: %s", reason)
		}
		holdings, err := ParseHoldings(msg.Body)
		if err != nil {
			return nil, err
		}
		book := account
		book.Holdings = holdings
		book.ImportedAt = time.Now().UTC()
		out = append(out, book)
	}
	_ = t.conn.SetDeadline(time.Time{})
	return out, nil
}

func portfolioReply(header map[string]any, requestID string) bool {
	return asInt(header["MSG_GRP"]) == 3 && asInt(header["MSG_TYP"]) == 102 && asString(header["CL_REQ_ID"]) == requestID
}

func (t *TradeConn) readPortfolio(requestID string, deadline time.Time) (MixMessage, error) {
	for {
		wait := time.Until(deadline)
		if wait <= 0 {
			return MixMessage{}, fmt.Errorf("portfolio reply timeout")
		}
		if err := t.conn.SetDeadline(time.Now().Add(wait)); err != nil {
			return MixMessage{}, err
		}
		line, err := ReadLine(t.r)
		if err != nil {
			return MixMessage{}, err
		}
		msg, err := ParseMixResponse(line)
		if err != nil {
			return MixMessage{}, err
		}
		if portfolioReply(msg.Header, requestID) {
			return msg, nil
		}
	}
}

func (t *TradeConn) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn == nil {
		return nil
	}
	err := t.conn.Close()
	t.conn = nil
	return err
}

func newRequestID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "0000000000000000"
	}
	return hex.EncodeToString(buf[:])
}

func stringMap(src map[string]any) map[string]string {
	out := make(map[string]string, len(src))
	for key, value := range src {
		out[strings.Trim(key, `"`)] = asString(unwrap(value))
	}
	return out
}

func splitHeader(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func stringList(v any) []string {
	switch rows := v.(type) {
	case string:
		if rows == "" {
			return nil
		}
		return []string{rows}
	case []any:
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			out = append(out, asString(row))
		}
		return out
	default:
		return nil
	}
}
