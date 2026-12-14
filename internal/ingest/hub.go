package ingest

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"borsax/internal/config"
	"borsax/internal/mail"
	"borsax/internal/market"
	"borsax/internal/mubasher"
	"borsax/internal/store"
)

type detailFunc func(exchange, symbol string, enable bool)

type pin struct {
	rest bool
	ws   map[*Client]struct{}
}

// ClientSendCap fits one pass over the CASE list. A full queue drops a trade.
const ClientSendCap = 1024

type Client struct {
	Send chan []byte
	dead bool
	mu   sync.Mutex
	want map[string]map[string]bool
}

func (c *Client) SetWant(key string, channels []string) {
	if len(channels) == 0 {
		channels = []string{"book", "trades"}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.want == nil {
		c.want = map[string]map[string]bool{}
	}
	c.want[key] = map[string]bool{}
	for _, ch := range channels {
		if ch == "book" || ch == "trades" {
			c.want[key][ch] = true
		}
	}
}

func (c *Client) ClearWant(key string) {
	c.mu.Lock()
	delete(c.want, key)
	c.mu.Unlock()
}

func (c *Client) Wants(key, channel string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.want[key][channel]
}

type Hub struct {
	cfg   config.Config
	store *store.Store
	loc   *time.Location

	mu         sync.RWMutex
	quotes     map[string]*market.Quote
	names      map[string]string
	books      map[string]*market.Book
	trades     map[string][]market.Trade
	bars       map[string]*market.Bar
	pins       map[string]*pin
	clients    map[*Client]struct{}
	dirtyQ     map[string]struct{}
	dirtyPub   map[string]struct{}
	dirtyB     map[string]*market.Bar
	dirtyBooks map[string]*market.Book
	pendingTr  []market.Trade
	connected  bool
	lastQuote  time.Time
	lastErr    string
	backfill   string
	kinds      map[string]string
	rules      map[string][]*market.AlertRule
	nextRule   int64
	mailq      chan alertMail
	sender     mail.Sender
	onDetail   detailFunc
	content    *mubasher.PriceConn
	contentGen int64
	trade      *mubasher.TradeConn
}

func New(cfg config.Config, st *store.Store) *Hub {
	loc, err := time.LoadLocation("Africa/Cairo")
	if err != nil {
		slog.Error("timezone", "err", err)
		os.Exit(1)
	}
	h := &Hub{
		cfg:        cfg,
		store:      st,
		loc:        loc,
		quotes:     map[string]*market.Quote{},
		names:      map[string]string{},
		books:      map[string]*market.Book{},
		trades:     map[string][]market.Trade{},
		bars:       map[string]*market.Bar{},
		pins:       map[string]*pin{},
		clients:    map[*Client]struct{}{},
		dirtyQ:     map[string]struct{}{},
		dirtyPub:   map[string]struct{}{},
		dirtyB:     map[string]*market.Bar{},
		dirtyBooks: map[string]*market.Book{},
		kinds:      map[string]string{},
		rules:      map[string][]*market.AlertRule{},
		mailq:      make(chan alertMail, 32),
		backfill:   "off",
	}
	for _, raw := range cfg.Pins {
		if cfg.MaxDetail > 0 && len(h.pins) >= cfg.MaxDetail {
			slog.Warn("pin cap reached", "symbol", raw)
			break
		}
		ex, sym, err := ParseSymbol(raw, cfg.Exchange)
		if err != nil {
			slog.Warn("skip pin", "symbol", raw, "err", err)
			continue
		}
		key := ex + "~" + sym
		h.pins[key] = &pin{rest: true, ws: map[*Client]struct{}{}}
	}
	return h
}

func (h *Hub) Load(ctx context.Context) error {
	if h.store == nil {
		return nil
	}
	instruments, err := h.store.LoadInstruments(ctx)
	if err != nil {
		return err
	}
	quotes, err := h.store.LoadQuotes(ctx)
	if err != nil {
		return err
	}
	// shortcut: the open minute and the one before it, load the retention window if a replay sends older prints.
	cut := time.Now().UTC().Truncate(time.Minute).Add(-time.Minute)
	minuteBars, err := h.store.LoadBarsSince(ctx, "1m", cut)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, inst := range instruments {
		h.names[inst.Key()] = inst.Name
		if inst.Kind != "" {
			h.kinds[inst.Key()] = inst.Kind
		}
	}
	for _, q := range quotes {
		cp := q
		if name := h.names[cp.ID()]; name != "" {
			cp.Name = name
		}
		cp.Key = cp.ID()
		h.quotes[cp.Key] = &cp
		if cp.UpdatedAt.After(h.lastQuote) {
			h.lastQuote = cp.UpdatedAt
		}
	}
	h.rememberMinuteBars(minuteBars)
	return nil
}

func (h *Hub) rememberMinuteBars(rows []market.Bar) {
	for _, row := range rows {
		bar := row
		bar.Bucket = bar.Bucket.UTC().Truncate(time.Minute)
		h.bars[minuteBarKey(bar.Exchange, bar.Symbol, bar.Bucket)] = &bar
	}
}

func (h *Hub) keepQuoteDirty(key string) {
	h.mu.Lock()
	h.dirtyPub[key] = struct{}{}
	h.mu.Unlock()
}

func ParseSymbol(value, defaultExchange string) (string, string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", "", ErrSymbol
	}
	if strings.Contains(value, "~") {
		ex, sym, _ := strings.Cut(value, "~")
		ex = strings.ToUpper(strings.TrimSpace(ex))
		sym = strings.ToUpper(strings.TrimSpace(sym))
		if ex == "" || sym == "" {
			return "", "", ErrSymbol
		}
		return ex, sym, nil
	}
	return strings.ToUpper(defaultExchange), strings.ToUpper(value), nil
}

var (
	ErrSymbol    = errors.New("invalid symbol")
	ErrCap       = errors.New("detail symbol cap")
	ErrPriceDown = errors.New("price session down")
)

func (h *Hub) SetConnected(v bool) {
	h.mu.Lock()
	h.connected = v
	h.mu.Unlock()
}

func (h *Hub) SetDetailFunc(fn detailFunc) {
	h.mu.Lock()
	h.onDetail = fn
	h.mu.Unlock()
}

type Status struct {
	Phoenix   bool
	Symbols   int
	LastQuote time.Time
	LastError string
	Stale     bool
	Backfill  string
}

func (h *Hub) Status() Status {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return Status{
		Phoenix:   h.connected,
		Symbols:   symbolCount(len(h.names), len(h.quotes)),
		LastQuote: h.lastQuote,
		LastError: h.lastErr,
		Stale:     feedStale(h.connected, h.lastQuote, time.Now(), h.cfg.StaleAfter, h.loc),
		Backfill:  h.backfill,
	}
}

func (h *Hub) SetLastError(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err == nil {
		h.lastErr = ""
		return
	}
	h.lastErr = err.Error()
}

func (h *Hub) setBackfill(gen int64, state string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.contentGen != gen {
		return
	}
	h.backfill = state
}

func (h *Hub) SetInstruments(rows []market.Instrument) {
	h.mu.Lock()
	defer h.mu.Unlock()
	names := make(map[string]string, len(rows))
	kinds := make(map[string]string, len(rows))
	for _, row := range rows {
		key := row.Key()
		names[key] = row.Name
		kind := row.Kind
		if kind == "" {
			kind = market.Classify(row.Symbol, row.Meta, h.cfg.IndexSymbols)
		}
		kinds[key] = kind
		if q := h.quotes[key]; q != nil {
			q.Name = row.Name
		}
	}
	for key := range h.quotes {
		if _, ok := names[key]; !ok {
			delete(h.quotes, key)
			delete(h.dirtyQ, key)
			delete(h.dirtyPub, key)
		}
	}
	h.names = names
	h.kinds = kinds
}

func (h *Hub) ApplyQuote(q market.Quote) market.Quote {
	if q.UpdatedAt.IsZero() {
		q.UpdatedAt = time.Now().UTC()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	key := q.ID()
	if name := h.names[key]; name != "" && q.Name == "" {
		q.Name = name
	}
	existing := h.quotes[key]
	if existing == nil {
		cp := q
		h.quotes[key] = &cp
		existing = &cp
	} else {
		market.MergeQuote(existing, &q)
	}
	existing.Key = key
	h.dirtyQ[key] = struct{}{}
	h.dirtyPub[key] = struct{}{}
	h.lastQuote = existing.UpdatedAt
	h.upsertDailyLocked(existing)
	out := *existing
	h.evalAlertsLocked(out)
	return out
}

func (h *Hub) upsertDailyLocked(q *market.Quote) {
	price := first(q.Close, q.Last)
	open := first(q.Open, price)
	if open == nil {
		return
	}
	high := first(q.High, open)
	low := first(q.Low, open)
	cl := first(q.Close, q.Last, open)
	if cl != nil && *cl == 0 {
		if alt := first(q.Last, open); alt != nil && *alt != 0 {
			cl = alt
		}
	}
	vol := 0.0
	if q.Volume != nil {
		vol = *q.Volume
	}
	bucket := dailyBucket(q.UpdatedAt, h.loc)
	barKey := q.ID() + "|1d|" + bucket.UTC().Format(time.RFC3339)
	bar := h.bars[barKey]
	if bar == nil {
		bar = &market.Bar{Exchange: q.Exchange, Symbol: q.Symbol, Interval: "1d", Bucket: bucket}
		h.bars[barKey] = bar
	}
	bar.Open = *open
	bar.High = *high
	bar.Low = *low
	bar.Close = *cl
	bar.Volume = vol
	h.dirtyB[barKey] = bar
}

func (h *Hub) ApplyBook(book market.Book) {
	if book.UpdatedAt.IsZero() {
		book.UpdatedAt = time.Now().UTC()
	}
	h.mu.Lock()
	cp := book
	h.books[book.Key()] = &cp
	h.dirtyBooks[book.Key()] = &cp
	clients := h.clientsForLocked(book.Key())
	h.mu.Unlock()
	msg := mustJSON(map[string]any{"type": "book", "app": "borsax", "data": book})
	fanoutWant(clients, book.Key(), "book", msg)
}

func (h *Hub) ApplyTrade(t market.Trade) {
	if t.TS.IsZero() {
		t.TS = time.Now().UTC()
	}
	h.mu.Lock()
	key := t.Key()
	list := append([]market.Trade{t}, h.trades[key]...)
	if len(list) > 200 {
		list = list[:200]
	}
	h.trades[key] = list
	h.pendingTr = append(h.pendingTr, t)
	if t.Price != nil {
		h.upsertMinuteLocked(t)
	}
	clients := h.clientsForLocked(key)
	h.mu.Unlock()
	msg := mustJSON(map[string]any{"type": "trade", "app": "borsax", "data": t})
	fanoutWant(clients, key, "trades", msg)
}

func (h *Hub) upsertMinuteLocked(t market.Trade) {
	bucket := t.TS.UTC().Truncate(time.Minute)
	barKey := minuteBarKey(t.Exchange, t.Symbol, bucket)
	bar := h.bars[barKey]
	price := *t.Price
	size := 0.0
	if t.Size != nil {
		size = *t.Size
	}
	if bar == nil {
		bar = &market.Bar{
			Exchange: t.Exchange, Symbol: t.Symbol, Interval: "1m", Bucket: bucket,
			Open: price, High: price, Low: price, Close: price, Volume: size,
		}
		h.bars[barKey] = bar
	} else {
		if price > bar.High {
			bar.High = price
		}
		if price < bar.Low {
			bar.Low = price
		}
		bar.Close = price
		bar.Volume += size
	}
	h.dirtyB[barKey] = bar
}

func (h *Hub) PinRest(raw string) error {
	ex, sym, err := ParseSymbol(raw, h.cfg.Exchange)
	if err != nil {
		return err
	}
	return h.hold(ex, sym, true, nil, 0)
}

func (h *Hub) UnpinRest(raw string) error {
	ex, sym, err := ParseSymbol(raw, h.cfg.Exchange)
	if err != nil {
		return err
	}
	h.release(ex+"~"+sym, false, nil)
	return nil
}

func (h *Hub) PinClient(c *Client, raw string, channels []string) error {
	ex, sym, err := ParseSymbol(raw, h.cfg.Exchange)
	if err != nil {
		return err
	}
	if err := h.hold(ex, sym, false, c, 1); err != nil {
		return err
	}
	c.SetWant(ex+"~"+sym, channels)
	return nil
}

func (h *Hub) UnpinClient(c *Client, raw string) {
	ex, sym, err := ParseSymbol(raw, h.cfg.Exchange)
	if err != nil {
		return
	}
	h.release(ex+"~"+sym, false, c)
	c.ClearWant(ex + "~" + sym)
}

func (h *Hub) DropClient(c *Client) {
	h.mu.Lock()
	c.dead = true
	delete(h.clients, c)
	var gone []string
	for key, p := range h.pins {
		if _, ok := p.ws[c]; ok {
			delete(p.ws, c)
			if !p.rest && len(p.ws) == 0 {
				delete(h.pins, key)
				gone = append(gone, key)
			}
		}
	}
	fn := h.onDetail
	h.mu.Unlock()
	if fn != nil {
		for _, key := range gone {
			ex, sym, _ := strings.Cut(key, "~")
			fn(ex, sym, false)
		}
	}
}

func (h *Hub) AddClient(c *Client) {
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
}

func (h *Hub) hold(ex, sym string, rest bool, c *Client, ws int) error {
	key := ex + "~" + sym
	h.mu.Lock()
	if c != nil && c.dead {
		h.mu.Unlock()
		return nil
	}
	p := h.pins[key]
	activeBefore := p != nil && pinActive(p)
	if !activeBefore && len(h.activePinsLocked()) >= h.cfg.MaxDetail && h.cfg.MaxDetail > 0 {
		h.mu.Unlock()
		return ErrCap
	}
	if p == nil {
		p = &pin{ws: map[*Client]struct{}{}}
		h.pins[key] = p
	}
	if rest {
		p.rest = true
	}
	if c != nil && ws > 0 {
		p.ws[c] = struct{}{}
	}
	fire := !activeBefore && pinActive(p)
	fn := h.onDetail
	h.mu.Unlock()
	if fire && fn != nil {
		fn(ex, sym, true)
	}
	return nil
}

func (h *Hub) release(key string, clearRest bool, c *Client) {
	h.mu.Lock()
	p := h.pins[key]
	if p == nil {
		h.mu.Unlock()
		return
	}
	was := pinActive(p)
	if clearRest || c == nil {
		p.rest = false
	}
	if c != nil {
		delete(p.ws, c)
	}
	if !p.rest && len(p.ws) == 0 {
		delete(h.pins, key)
	}
	fire := was && (h.pins[key] == nil || !pinActive(h.pins[key]))
	fn := h.onDetail
	h.mu.Unlock()
	if fire && fn != nil {
		ex, sym, _ := strings.Cut(key, "~")
		fn(ex, sym, false)
	}
}

func pinActive(p *pin) bool {
	return p.rest || len(p.ws) > 0
}

func (h *Hub) activePinsLocked() []string {
	var keys []string
	for key, p := range h.pins {
		if pinActive(p) {
			keys = append(keys, key)
		}
	}
	return keys
}

func (h *Hub) DetailSymbols() [][2]string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out [][2]string
	for _, key := range h.activePinsLocked() {
		ex, sym, _ := strings.Cut(key, "~")
		out = append(out, [2]string{ex, sym})
	}
	return out
}

func (h *Hub) clientsForLocked(key string) []*Client {
	p := h.pins[key]
	if p == nil {
		return nil
	}
	var out []*Client
	for c := range p.ws {
		out = append(out, c)
	}
	return out
}

func (h *Hub) TakeFlush() (quotes []market.Quote, bars []market.Bar, trades []market.Trade, books []market.Book) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for key := range h.dirtyQ {
		if q := h.quotes[key]; q != nil {
			quotes = append(quotes, *q)
		}
	}
	h.dirtyQ = map[string]struct{}{}
	for _, b := range h.dirtyB {
		cp := *b
		bars = append(bars, cp)
	}
	h.dirtyB = map[string]*market.Bar{}
	trades = h.pendingTr
	h.pendingTr = nil
	for _, b := range h.dirtyBooks {
		books = append(books, *b)
	}
	h.dirtyBooks = map[string]*market.Book{}
	return quotes, bars, trades, books
}

func (h *Hub) DirtyQuotes() []market.Quote {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []market.Quote
	for key := range h.dirtyPub {
		if q := h.quotes[key]; q != nil {
			out = append(out, *q)
		}
	}
	h.dirtyPub = map[string]struct{}{}
	return out
}

func (h *Hub) Clients() []*Client {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*Client, 0, len(h.clients))
	for c := range h.clients {
		out = append(out, c)
	}
	return out
}

func (h *Hub) Snapshot() []market.Quote {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]market.Quote, 0, len(h.quotes))
	seen := map[string]struct{}{}
	for _, q := range h.quotes {
		cp := *q
		if cp.Name == "" {
			cp.Name = h.names[cp.ID()]
			cp.Key = cp.ID()
		}
		seen[cp.ID()] = struct{}{}
		out = append(out, cp)
	}
	for key, name := range h.names {
		if _, ok := seen[key]; ok {
			continue
		}
		ex, sym, _ := strings.Cut(key, "~")
		out = append(out, market.Quote{Exchange: ex, Symbol: sym, Name: name, Key: key})
	}
	return out
}

func (h *Hub) Quote(raw string) (market.Quote, bool) {
	ex, sym, err := ParseSymbol(raw, h.cfg.Exchange)
	if err != nil {
		return market.Quote{}, false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	q := h.quotes[ex+"~"+sym]
	if q == nil {
		return market.Quote{}, false
	}
	cp := *q
	if cp.Name == "" {
		cp.Name = h.names[cp.ID()]
		cp.Key = cp.ID()
	}
	return cp, true
}

func (h *Hub) Instruments(q, kind string) []market.Instrument {
	h.mu.RLock()
	defer h.mu.RUnlock()
	q = strings.ToUpper(q)
	kind = strings.ToLower(kind)
	out := []market.Instrument{}
	for key, name := range h.names {
		ex, sym, _ := strings.Cut(key, "~")
		rowKind := h.kinds[key]
		if rowKind == "" {
			rowKind = "equity"
		}
		if kind != "" && rowKind != kind {
			continue
		}
		if q != "" && !strings.Contains(strings.ToUpper(sym), q) && !strings.Contains(strings.ToUpper(name), q) {
			continue
		}
		out = append(out, market.Instrument{Exchange: ex, Symbol: sym, Name: name, Kind: rowKind})
	}
	return out
}

func (h *Hub) Kinds() map[string]string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make(map[string]string, len(h.kinds))
	for key, kind := range h.kinds {
		out[key] = kind
	}
	return out
}

func (h *Hub) Book(raw string) (market.Book, bool) {
	ex, sym, err := ParseSymbol(raw, h.cfg.Exchange)
	if err != nil {
		return market.Book{}, false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	b := h.books[ex+"~"+sym]
	if b == nil {
		return market.Book{}, false
	}
	return *b, true
}

func (h *Hub) Trades(raw string, limit int) []market.Trade {
	ex, sym, err := ParseSymbol(raw, h.cfg.Exchange)
	if err != nil {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	list := h.trades[ex+"~"+sym]
	if limit <= 0 || limit > len(list) {
		limit = len(list)
	}
	out := make([]market.Trade, limit)
	copy(out, list[:limit])
	return out
}

func (h *Hub) Bars(raw, interval string) []market.Bar {
	ex, sym, err := ParseSymbol(raw, h.cfg.Exchange)
	if err != nil {
		return nil
	}
	prefix := ex + "~" + sym + "|" + interval + "|"
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []market.Bar
	for key, bar := range h.bars {
		if strings.HasPrefix(key, prefix) {
			out = append(out, *bar)
		}
	}
	return out
}

func minuteBarKey(exchange, symbol string, bucket time.Time) string {
	return exchange + "~" + symbol + "|1m|" + bucket.UTC().Truncate(time.Minute).Format(time.RFC3339)
}

func dailyBucket(t time.Time, loc *time.Location) time.Time {
	local := t.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).UTC()
}

func first(vals ...*float64) *float64 {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

func symbolCount(names, quotes int) int {
	if quotes > names {
		return quotes
	}
	return names
}

func fanoutWant(clients []*Client, key, channel string, msg []byte) bool {
	sentAll := true
	for _, c := range clients {
		if key != "" && !c.Wants(key, channel) {
			continue
		}
		select {
		case c.Send <- msg:
		default:
			sentAll = false
		}
	}
	return sentAll
}
