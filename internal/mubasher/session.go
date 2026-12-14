package mubasher

import (
	"bufio"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var TradeServers = []string{
	"egtrs1.mubashertrade.com:9996",
	"egtrs2.mubashertrade.com:9996",
	"egtrs3.mubashertrade.com:9996",
}

type Session struct {
	UserID     string
	SessionID  string
	SSO        string
	LoginName  string
	PriceAuth  map[string]string
	AuthStatus int
}

func Login(username, password string) (*TradeConn, error) {
	var last error
	for _, addr := range TradeServers {
		host, _, _ := net.SplitHostPort(addr)
		conn, err := loginHost(host, addr, username, password)
		if err == nil {
			return conn, nil
		}
		last = err
	}
	return nil, fmt.Errorf("trade login: %w", last)
}

func loginHost(host, addr, username, password string) (*TradeConn, error) {
	dialer := &net.Dialer{Timeout: 20 * time.Second}
	raw, err := dialer.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}
	if tcp, ok := raw.(*net.TCPConn); ok {
		_ = tcp.SetKeepAlive(true)
		_ = tcp.SetKeepAlivePeriod(30 * time.Second)
	}
	conn := tls.Client(raw, &tls.Config{
		// The saved certificate hash is the check. A public CA rejects this broker.
		InsecureSkipVerify: true,
		ServerName:         host,
		MinVersion:         tls.VersionTLS12,
		MaxVersion:         tls.VersionTLS12,
	})
	fail := func(err error) (*TradeConn, error) {
		conn.Close()
		return nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return fail(err)
	}
	if err := conn.Handshake(); err != nil {
		return fail(err)
	}
	if err := pinBrokerCert(conn); err != nil {
		return fail(err)
	}
	if _, err := conn.Write([]byte(BuildLoginRequest(username, password, "0.0.0.0"))); err != nil {
		return fail(err)
	}
	trade := &TradeConn{conn: conn, r: bufio.NewReader(conn)}
	line, err := ReadLine(trade.r)
	if err != nil {
		return fail(err)
	}
	msg, err := ParseMixResponse(line)
	if err != nil {
		return fail(err)
	}
	if asInt(msg.Header["RES_STS"]) == 0 && msg.Header["RES_STS"] != nil {
		return fail(fmt.Errorf("trade login rejected: %v", msg.Header["ERR_CODE"]))
	}
	if asInt(msg.Header["MSG_GRP"]) != 5 || asInt(msg.Header["MSG_TYP"]) != 101 {
		return fail(fmt.Errorf("unexpected trade response: %v", msg.Header))
	}
	authStatus := asInt(msg.Body["AUTH_STS"])
	switch authStatus {
	case 1, 2, 3, 7:
	default:
		return fail(fmt.Errorf("authentication failed (AUTH_STS=%d): %s", authStatus, asString(msg.Body["REJ_RESN"])))
	}
	if authStatus != 1 {
		return fail(fmt.Errorf("login incomplete (AUTH_STS=%d)", authStatus))
	}
	price := map[string]string{}
	if rawAuth, ok := msg.Body["PRICE_AUTH_DATA"].(map[string]any); ok {
		for k, v := range rawAuth {
			price[k] = asString(v)
		}
	}
	for _, key := range []string{"ADV_PRICE_SERVER_LIST", "RUBIX_HTTP_PRICE_URLS"} {
		if v, ok := msg.Body[key]; ok {
			price[key] = asString(v)
		}
	}
	trade.Session = Session{
		UserID:     asString(msg.Body["USR_ID"]),
		SessionID:  asString(msg.Header["SESN_ID"]),
		SSO:        asString(msg.Body["ENC_SEC_TKN"]),
		LoginName:  asString(msg.Body["LGN_NME"]),
		PriceAuth:  price,
		AuthStatus: authStatus,
	}
	trade.Accounts = ParseAccounts(msg.Body)
	_ = conn.SetDeadline(time.Time{})
	return trade, nil
}

// shortcut: the first login trusts the certificate it sees, delete the saved hash after a network you do not trust.
func pinBrokerCert(conn *tls.Conn) error {
	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return fmt.Errorf("broker presented no certificate")
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	return rememberCert(filepath.Join(dir, "borsax", "broker.sha256"), certs[0].Raw)
}

func rememberCert(path string, raw []byte) error {
	sum := sha256.Sum256(raw)
	got := hex.EncodeToString(sum[:])
	prev, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		return os.WriteFile(path, []byte(got+"\n"), 0o600)
	}
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(prev)) != got {
		return fmt.Errorf("broker certificate changed")
	}
	return nil
}

// PriceConn is one Phoenix TCP session. Writes are serialized; reads use the buffered reader.
type PriceConn struct {
	conn    net.Conn
	r       *bufio.Reader
	mu      sync.Mutex
	Session string
	WebURL  string
}

func DialPrice(ep Endpoint, userID, exchange, pricePassword string) (*PriceConn, error) {
	return dialAuth(ep, BuildRealtimeAuth(ep.SSO, userID, exchange, pricePassword, "*"), "price auth rejected")
}

func DialContent(ep Endpoint, userID, loginName, sso, sessionID string) (*PriceConn, error) {
	// Field 22 is the realtime session id. The Pro client copies it onto the
	// content socket before auth. "*" is only the placeholder before that copy.
	return dialAuth(ep, BuildContentAuth(sessionID, loginName, userID, sso), "content auth rejected")
}

func dialAuth(ep Endpoint, auth, reject string) (*PriceConn, error) {
	if ep.Port == 0 {
		return nil, fmt.Errorf("price endpoint %s has no port", ep.Host)
	}
	dialer := &net.Dialer{Timeout: 20 * time.Second}
	conn, err := dialer.Dial("tcp", net.JoinHostPort(ep.Host, strconv.Itoa(ep.Port)))
	if err != nil {
		return nil, err
	}
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetKeepAlive(true)
		_ = tcp.SetKeepAlivePeriod(30 * time.Second)
	}
	if err := conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		conn.Close()
		return nil, err
	}
	pc := &PriceConn{conn: conn, r: bufio.NewReader(conn)}
	if _, err := conn.Write([]byte(auth)); err != nil {
		conn.Close()
		return nil, err
	}
	line, err := ReadLine(pc.r)
	if err != nil {
		conn.Close()
		return nil, err
	}
	fields := ParseAuthResponse(line)
	if fields[30] != "1" {
		conn.Close()
		return nil, fmt.Errorf("%s", reject)
	}
	pc.Session = fields[22]
	pc.WebURL = fields[116]
	_ = conn.SetDeadline(time.Time{})
	return pc, nil
}

func (p *PriceConn) Write(msg string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, err := p.conn.Write([]byte(msg))
	return err
}

func (p *PriceConn) SubscribeQuote(exchange, symbol string) error {
	return p.Write(SubscribeMessage(MsgQuote, exchange, symbol, true))
}

func (p *PriceConn) SubscribeDetail(exchange, symbol string, enable bool) error {
	if err := p.Write(SubscribeMessage(MsgDepth, exchange, symbol, enable)); err != nil {
		return err
	}
	return p.Write(SubscribeMessage(MsgTrades, exchange, symbol, enable))
}

func (p *PriceConn) ReadFrame() (byte, []byte, error) {
	return ReadFrame(p.r)
}

func (p *PriceConn) ReadContentFrame() (byte, []byte, error) {
	return ReadContentFrame(p.r)
}

func (p *PriceConn) Close() error {
	return p.conn.Close()
}
