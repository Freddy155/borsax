package ingest

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"borsax/internal/market"
	"borsax/internal/mubasher"
)

func (h *Hub) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		h.flushLoop(ctx)
	}()
	defer wg.Wait()
	go h.publishLoop(ctx)
	go h.retainLoop(ctx)
	go h.alertLoop(ctx)
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := h.session(ctx)
		h.SetConnected(false)
		h.SetDetailFunc(nil)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Warn("price session ended", "err", err)
			h.SetLastError(errors.New(healthMessage(err)))
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
		if err == nil {
			backoff = time.Second
		}
	}
}

func (h *Hub) session(ctx context.Context) error {
	if h.cfg.Username == "" || h.cfg.Password == "" {
		return errNoCreds
	}
	trade, err := mubasher.Login(h.cfg.Username, h.cfg.Password)
	if err != nil {
		return err
	}
	defer h.clearTrade(trade)
	h.setTrade(trade)
	h.pullPortfolios(ctx, trade)
	svr := trade.PriceAuth["SVR_INF"]
	ep, err := mubasher.ParseSVRInf(svr, trade.SSO)
	if err != nil {
		return err
	}
	// Fields 20 and 134 are the login token. SVR_INF part 4 is a different value and the price server rejects it.
	ep.SSO = trade.SSO
	conn, err := mubasher.DialPrice(ep, trade.UserID, h.cfg.Exchange, h.cfg.PricePassword)
	if err != nil {
		return err
	}
	defer conn.Close()
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	closeWhenDone(sctx, conn)
	host := ep.Hostname
	if host == "" {
		host = ep.Host
	}
	instruments, err := mubasher.FetchMaster(sctx, nil, conn.WebURL, host, conn.Session, h.cfg.Exchange)
	if err != nil {
		return err
	}
	var universe []market.Instrument
	wantEx := strings.ToUpper(h.cfg.Exchange)
	for _, inst := range instruments {
		if strings.EqualFold(inst.Exchange, wantEx) {
			inst.Exchange = strings.ToUpper(inst.Exchange)
			inst.Symbol = strings.ToUpper(inst.Symbol)
			inst.Kind = market.Classify(inst.Symbol, inst.Meta, h.cfg.IndexSymbols)
			universe = append(universe, inst)
		}
	}
	indexes, err := mubasher.FetchIndices(sctx, nil, conn.WebURL, host, conn.Session, h.cfg.Exchange)
	if err != nil {
		slog.Warn("index master", "err", err)
	} else {
		universe = appendIndexes(universe, indexes)
	}
	if len(universe) == 0 {
		return errEmptyMaster
	}
	h.SetInstruments(universe)
	if h.store != nil {
		wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = h.store.UpsertInstruments(wctx, universe)
		if err != nil {
			slog.Warn("instrument persist failed", "err", err)
		}
		if err = h.store.DropAbsent(wctx, universe); err != nil {
			slog.Warn("drop absent instruments", "err", err)
		}
		cancel()
	}
	h.SetConnected(true)
	h.SetLastError(nil)
	gen := h.nextContentGen()
	go h.runContent(gen, ep, svr, trade.PriceAuth["ADV_PRICE_SERVER_LIST"], trade.UserID, trade.LoginName, trade.SSO, conn.Session)
	defer h.closeContent(gen)
	h.SetDetailFunc(func(exchange, symbol string, enable bool) {
		if err := conn.SubscribeDetail(exchange, symbol, enable); err != nil {
			slog.Warn("detail subscribe", "symbol", exchange+"~"+symbol, "err", err)
		}
		if enable {
			if err := h.writeContent(gen, h.historyRequest(exchange, symbol)); err != nil {
				slog.Warn("ohlc backlog", "symbol", exchange+"~"+symbol, "err", err)
			}
		}
	})
	nIndex := 0
	for _, inst := range universe {
		if inst.Kind == "index" {
			nIndex++
		}
	}
	slog.Info("price session up", "host", ep.Host, "symbols", len(universe), "indexes", nIndex)

	errc := make(chan error, 2)
	go func() { errc <- subscribeAll(sctx, conn, universe, h.DetailSymbols()) }()
	go func() {
		err := readLoop(conn, h)
		cancel()
		errc <- err
	}()
	var readErr error
	for i := 0; i < 2; i++ {
		err := <-errc
		if err != nil && readErr == nil {
			readErr = err
			cancel()
			_ = conn.Close()
		}
	}
	return readErr
}

func (h *Hub) nextContentGen() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.contentGen++
	return h.contentGen
}

func (h *Hub) runContent(gen int64, realtime mubasher.Endpoint, svr, adv, userID, loginName, sso, sessionID string) {
	ep := mubasher.ContentEndpoint(adv, svr, realtime)
	if ep.Host == "" || ep.Port == 0 {
		h.setBackfill(gen, "unavailable: no content host")
		return
	}
	conn, err := mubasher.DialContent(ep, userID, loginName, sso, sessionID)
	if err != nil {
		slog.Warn("content dial", "host", ep.Host, "err", err)
		h.setBackfill(gen, "unavailable")
		return
	}
	if !h.attachContent(gen, conn) {
		conn.Close()
		return
	}
	h.setBackfill(gen, "connected")
	h.requestHistory(gen)
	for {
		kind, body, err := conn.ReadContentFrame()
		if err != nil {
			slog.Warn("content read", "err", err)
			h.setBackfill(gen, "unavailable")
			h.detachContent(gen)
			return
		}
		bars, ok := mubasher.ParseOHLCFrame(kind, body)
		if ok {
			h.AddDailyBars(bars)
		}
	}
}

func (h *Hub) attachContent(gen int64, conn *mubasher.PriceConn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.contentGen != gen {
		return false
	}
	h.content = conn
	return true
}

func (h *Hub) closeContent(gen int64) {
	h.mu.Lock()
	if h.contentGen != gen {
		h.mu.Unlock()
		return
	}
	conn := h.content
	h.content = nil
	h.contentGen++
	h.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
}

func (h *Hub) detachContent(gen int64) {
	h.mu.Lock()
	if h.contentGen == gen {
		h.content = nil
	}
	h.mu.Unlock()
}

func (h *Hub) requestHistory(gen int64) {
	seen := map[string]struct{}{}
	for _, pair := range h.DetailSymbols() {
		seen[pair[0]+"~"+pair[1]] = struct{}{}
		if err := h.writeContent(gen, h.historyRequest(pair[0], pair[1])); err != nil {
			slog.Warn("ohlc backlog", "symbol", pair[0]+"~"+pair[1], "err", err)
		}
	}
	for _, sym := range market.MainIndices {
		ex := h.exchangeOf(sym)
		if ex == "" {
			continue
		}
		key := ex + "~" + sym
		if _, ok := seen[key]; ok {
			continue
		}
		if err := h.writeContent(gen, h.historyRequest(ex, sym)); err != nil {
			slog.Warn("ohlc backlog", "symbol", key, "err", err)
		}
	}
}

func (h *Hub) historyRequest(exchange, symbol string) string {
	now := time.Now().In(h.loc)
	start := now.AddDate(-10, 0, 0).Format("20060102150405")
	end := now.AddDate(0, 0, 2).Format("20060102150405")
	token := exchange + "~" + symbol + "~" + strconv.FormatInt(now.UnixNano(), 10)
	return mubasher.SymbolHistory(token, exchange, symbol, start, end)
}

func (h *Hub) exchangeOf(symbol string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	want := strings.ToUpper(symbol)
	for key, kind := range h.kinds {
		if kind != "index" {
			continue
		}
		ex, sym, _ := strings.Cut(key, "~")
		if sym == want && ex != "" {
			return ex
		}
	}
	return ""
}

func appendIndexes(universe, indexes []market.Instrument) []market.Instrument {
	have := map[string]struct{}{}
	for _, inst := range universe {
		have[inst.Key()] = struct{}{}
	}
	for _, inst := range indexes {
		if _, ok := have[inst.Key()]; ok {
			continue
		}
		inst.Kind = "index"
		universe = append(universe, inst)
		have[inst.Key()] = struct{}{}
	}
	return universe
}

func (h *Hub) writeContent(gen int64, msg string) error {
	h.mu.Lock()
	conn := h.content
	ok := h.contentGen == gen && conn != nil
	h.mu.Unlock()
	if !ok {
		return nil
	}
	return conn.Write(msg)
}

func (h *Hub) AddDailyBars(bars []market.Bar) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, bar := range bars {
		bar.Interval = "1d"
		y, m, d := bar.Bucket.UTC().Date()
		bar.Bucket = time.Date(y, m, d, 0, 0, 0, 0, h.loc).UTC()
		cp := bar
		key := cp.Key() + "|1d|" + cp.Bucket.UTC().Format(time.RFC3339)
		if prev := h.bars[key]; prev != nil && cp.Close == 0 && prev.Close != 0 {
			cp.Close = prev.Close
		}
		h.bars[key] = &cp
		h.dirtyB[key] = &cp
	}
}

func subscribeAll(ctx context.Context, conn *mubasher.PriceConn, universe []market.Instrument, detail [][2]string) error {
	for i, inst := range universe {
		if err := conn.SubscribeQuote(inst.Exchange, inst.Symbol); err != nil {
			return err
		}
		if (i+1)%25 == 0 {
			if err := sleep(ctx, 30*time.Millisecond); err != nil {
				return err
			}
		}
	}
	for _, pair := range detail {
		if err := conn.SubscribeDetail(pair[0], pair[1], true); err != nil {
			return err
		}
	}
	return nil
}

func readLoop(conn *mubasher.PriceConn, h *Hub) error {
	for {
		kind, body, err := conn.ReadFrame()
		if err != nil {
			return err
		}
		if len(body) == 0 && kind == 0 {
			continue
		}
		switch kind {
		case mubasher.MsgQuote, mubasher.MsgQuoteAdv:
			ex, sym, fields := mubasher.ParseSymbolFields(body)
			ex, sym = strings.ToUpper(ex), strings.ToUpper(sym)
			if ex == "" || sym == "" {
				continue
			}
			q := mubasher.FieldsToQuote(ex, sym, fields)
			q.Exchange, q.Symbol = ex, sym
			h.ApplyQuote(q)
		case mubasher.MsgDepth, mubasher.MsgDepthAdv:
			ex, sym, levels := mubasher.ParseDepth(body)
			ex, sym = strings.ToUpper(ex), strings.ToUpper(sym)
			if ex == "" || sym == "" {
				continue
			}
			h.ApplyBook(market.Book{Exchange: ex, Symbol: sym, Levels: levels, UpdatedAt: time.Now().UTC()})
		case mubasher.MsgTrades, mubasher.MsgTradesAdv:
			tick, ok := mubasher.ParseTrade(body, time.Now().In(h.loc))
			if ok {
				tick.Exchange = strings.ToUpper(tick.Exchange)
				tick.Symbol = strings.ToUpper(tick.Symbol)
				h.ApplyTrade(tick)
			}
		}
	}
}

func (h *Hub) publishLoop(ctx context.Context) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			h.publishOnce()
		}
	}
}

func (h *Hub) publishOnce() {
	quotes := h.DirtyQuotes()
	if len(quotes) == 0 {
		return
	}
	clients := h.Clients()
	for _, q := range quotes {
		if !fanoutWant(clients, "", "", mustJSON(map[string]any{"type": "quote", "app": "borsax", "data": q})) {
			h.keepQuoteDirty(q.ID())
		}
	}
}

func (h *Hub) flushLoop(ctx context.Context) {
	every := h.cfg.QuoteFlush
	if every <= 0 {
		every = 2 * time.Second
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			h.flushOnce(context.Background())
			return
		case <-tick.C:
			h.flushOnce(ctx)
		}
	}
}

func (h *Hub) flushOnce(ctx context.Context) {
	if h.store == nil {
		h.TakeFlush()
		return
	}
	quotes, bars, trades, books := h.TakeFlush()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := h.store.UpsertQuotes(wctx, quotes); err != nil {
		slog.Warn("quote flush", "err", err)
		h.requeueQuotes(quotes)
	}
	if err := h.store.UpsertBars(wctx, bars); err != nil {
		slog.Warn("bar flush", "err", err)
		h.requeueBars(bars)
	}
	if err := h.store.InsertTrades(wctx, trades); err != nil {
		slog.Warn("trade flush", "err", err)
		h.requeueTrades(trades)
	}
	var failedBooks []market.Book
	for _, book := range books {
		if err := h.store.UpsertBook(wctx, book); err != nil {
			slog.Warn("book flush", "err", err)
			failedBooks = append(failedBooks, book)
		}
	}
	h.requeueBooks(failedBooks)
}

func (h *Hub) requeueQuotes(rows []market.Quote) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, q := range rows {
		h.dirtyQ[q.ID()] = struct{}{}
	}
}

func (h *Hub) requeueBars(rows []market.Bar) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range rows {
		key := rows[i].Key() + "|" + rows[i].Interval + "|" + rows[i].Bucket.UTC().Format(time.RFC3339)
		if cur := h.bars[key]; cur != nil {
			h.dirtyB[key] = cur
		}
	}
}

// shortcut: 5000 prints, raise it if a pinned name trades faster than the flush drains.
const maxPendingTrades = 5000

func (h *Hub) requeueTrades(rows []market.Trade) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pendingTr = append(rows, h.pendingTr...)
	if len(h.pendingTr) <= maxPendingTrades {
		return
	}
	drop := len(h.pendingTr) - maxPendingTrades
	h.pendingTr = h.pendingTr[drop:]
	slog.Warn("dropped trades while the database was down", "n", drop)
}

func (h *Hub) requeueBooks(rows []market.Book) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range rows {
		if cur := h.books[rows[i].Key()]; cur != nil {
			h.dirtyBooks[rows[i].Key()] = cur
		}
	}
}

func (h *Hub) retainLoop(ctx context.Context) {
	h.retain(ctx)
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			h.retain(ctx)
		}
	}
}

func (h *Hub) retain(ctx context.Context) {
	h.dropOldMinuteBars()
	h.dropOldDailyBars()
	if h.store == nil {
		return
	}
	now := time.Now().UTC()
	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if h.cfg.TradeRetention > 0 {
		if err := h.store.DeleteOldTrades(wctx, now.Add(-h.cfg.TradeRetention)); err != nil {
			slog.Warn("trade retention", "err", err)
		}
	}
	if h.cfg.MinuteRetention > 0 {
		if err := h.store.DeleteOldBars(wctx, "1m", now.Add(-h.cfg.MinuteRetention)); err != nil {
			slog.Warn("bar retention", "err", err)
		}
	}
}

func (h *Hub) dropOldDailyBars() {
	cut := dailyBucket(time.Now(), h.loc)
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, bar := range h.bars {
		if bar.Interval != "1d" || !bar.Bucket.Before(cut) {
			continue
		}
		if _, dirty := h.dirtyB[key]; dirty {
			continue
		}
		delete(h.bars, key)
	}
}

func (h *Hub) dropOldMinuteBars() {
	if h.cfg.MinuteRetention <= 0 {
		return
	}
	cut := time.Now().UTC().Add(-h.cfg.MinuteRetention)
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, bar := range h.bars {
		if bar.Interval == "1m" && bar.Bucket.Before(cut) {
			delete(h.bars, key)
			delete(h.dirtyB, key)
		}
	}
}

func closeWhenDone(ctx context.Context, c interface{ Close() error }) {
	go func() {
		<-ctx.Done()
		_ = c.Close()
	}()
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

const (
	errNoCreds     symbolError = "mubasher credentials are not set"
	errEmptyMaster symbolError = "symbol master returned no rows"
)

type symbolError string

func (e symbolError) Error() string { return string(e) }

func healthMessage(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, errNoCreds) || errors.Is(err, errEmptyMaster) {
		return err.Error()
	}
	text := err.Error()
	switch {
	case strings.Contains(text, "price auth rejected"):
		return "price auth rejected"
	case strings.Contains(text, "trade login") || strings.Contains(text, "authentication failed") || strings.Contains(text, "AUTH_STS") || strings.Contains(text, "unexpected trade"):
		return "trade login failed"
	case strings.Contains(text, "SVR_INF") || strings.Contains(text, "svr port"):
		return "price login failed"
	default:
		return "price session ended"
	}
}
