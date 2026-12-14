package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"borsax/internal/config"
	"borsax/internal/ingest"
	"borsax/internal/market"
	"borsax/internal/store"
)

type Server struct {
	cfg        config.Config
	hub        *ingest.Hub
	store      *store.Store
	staticFeed string // tests only: a feed key accepted without Postgres
	useMu      sync.Mutex
	use        map[int64]*useHit
}

type useHit struct {
	requests int64
	messages int64
	in       int64
	out      int64
}

func New(cfg config.Config, hub *ingest.Hub, st *store.Store) *Server {
	return &Server{cfg: cfg, hub: hub, store: st}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /docs", s.docs)
	mux.HandleFunc("GET /openapi.yaml", s.openAPI)
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("GET /me", s.me)
	mux.HandleFunc("POST /tokens", s.createToken)
	mux.HandleFunc("GET /tokens", s.listTokens)
	mux.HandleFunc("GET /tokens/{id}", s.getToken)
	mux.HandleFunc("PATCH /tokens/{id}", s.patchToken)
	mux.HandleFunc("DELETE /tokens/{id}", s.deleteToken)
	mux.HandleFunc("GET /settings/mail", s.getMail)
	mux.HandleFunc("PUT /settings/mail", s.putMail)
	mux.HandleFunc("GET /watchlists", s.listWatchlists)
	mux.HandleFunc("POST /watchlists", s.createWatchlist)
	mux.HandleFunc("GET /watchlists/{id}", s.getWatchlist)
	mux.HandleFunc("PUT /watchlists/{id}", s.putWatchlist)
	mux.HandleFunc("DELETE /watchlists/{id}", s.deleteWatchlist)
	mux.HandleFunc("GET /indices", s.indices)
	mux.HandleFunc("GET /instruments", s.instruments)
	mux.HandleFunc("GET /quotes", s.quotes)
	mux.HandleFunc("GET /quotes/{symbol}", s.quote)
	mux.HandleFunc("GET /bars/{symbol}", s.bars)
	mux.HandleFunc("GET /trades/{symbol}", s.trades)
	mux.HandleFunc("GET /books/{symbol}", s.book)
	mux.HandleFunc("PUT /pins/{symbol}", s.pin)
	mux.HandleFunc("DELETE /pins/{symbol}", s.unpin)
	mux.HandleFunc("GET /alerts", s.listAlerts)
	mux.HandleFunc("POST /alerts", s.createAlert)
	mux.HandleFunc("DELETE /alerts/{id}", s.deleteAlert)
	mux.HandleFunc("GET /portfolios", s.listPortfolios)
	mux.HandleFunc("POST /portfolios/import", s.importPortfolios)
	mux.HandleFunc("GET /portfolios/{account}/holdings", s.portfolioHoldings)
	mux.HandleFunc("POST /statements", s.createStatement)
	mux.HandleFunc("GET /statements", s.listStatements)
	mux.HandleFunc("GET /statements/{id}", s.statementPDF)
	mux.HandleFunc("GET /ws", s.ws)
	return limitBody(s.auth(mux))
}

// A large body can exhaust memory and drop the price feed.
func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) Listen(ctx context.Context) error {
	usageDone := make(chan struct{})
	go func() {
		defer close(usageDone)
		s.usageLoop(ctx)
	}()
	srv := &http.Server{
		Addr:              s.cfg.HTTPAddr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case <-ctx.Done():
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut)
		<-usageDone
		return nil
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

type principal struct {
	Admin bool
	KeyID int64
}

type ctxKey int

const principalKey ctxKey = 1

func publicRoute(r *http.Request) bool {
	switch {
	case r.Method == http.MethodGet && (r.URL.Path == "/health" || r.URL.Path == "/docs" || r.URL.Path == "/openapi.yaml"):
		return true
	case r.Method == http.MethodPost && r.URL.Path == "/login":
		return true
	default:
		return false
	}
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	const scheme = "bearer "
	if len(h) >= len(scheme) && strings.EqualFold(h[:len(scheme)], scheme) {
		h = h[len(scheme):]
	} else {
		h = ""
	}
	if h == "" {
		h = r.URL.Query().Get("token")
	}
	return h
}

func adminOnly(r *http.Request) bool {
	p := r.URL.Path
	switch {
	case p == "/me" || p == "/tokens" || strings.HasPrefix(p, "/tokens/"):
		return true
	case p == "/settings/mail" || strings.HasPrefix(p, "/watchlists") || strings.HasPrefix(p, "/alerts"):
		return true
	case p == "/portfolios" || strings.HasPrefix(p, "/portfolios/") || p == "/statements" || strings.HasPrefix(p, "/statements/"):
		return true
	default:
		return false
	}
}

func (s *Server) identify(r *http.Request) (principal, error) {
	got := bearer(r)
	if got == "" {
		return principal{}, store.ErrNotFound
	}
	if s.store != nil {
		admin, keyID, err := s.store.AuthSecret(r.Context(), got)
		if err == nil {
			return principal{Admin: admin, KeyID: keyID}, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return principal{}, err
		}
	}
	if s.staticFeed != "" && got == s.staticFeed {
		return principal{KeyID: -1}, nil
	}
	return principal{}, store.ErrNotFound
}

func authFailure(err error) (int, string) {
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusUnauthorized, "unauthorized"
	}
	return http.StatusServiceUnavailable, "unavailable"
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if publicRoute(r) {
			next.ServeHTTP(w, r)
			return
		}
		p, err := s.identify(r)
		if err != nil {
			code, msg := authFailure(err)
			if code == http.StatusServiceUnavailable {
				slog.Warn("auth", "err", err)
			}
			writeErr(w, code, msg)
			return
		}
		if adminOnly(r) && !p.Admin {
			writeErr(w, http.StatusForbidden, "admin token required")
			return
		}
		if !p.Admin && p.KeyID == 0 {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), principalKey, p))
		if p.KeyID <= 0 || r.URL.Path == "/ws" {
			next.ServeHTTP(w, r)
			return
		}
		cw := &countWriter{ResponseWriter: w}
		next.ServeHTTP(cw, r)
		in := int64(len(r.URL.RequestURI()))
		if r.ContentLength > 0 {
			in += r.ContentLength
		}
		s.addUse(p.KeyID, 1, 0, in, int64(cw.n))
	})
}

type countWriter struct {
	http.ResponseWriter
	n int
}

func (c *countWriter) Write(b []byte) (int, error) {
	n, err := c.ResponseWriter.Write(b)
	c.n += n
	return n, err
}

func (s *Server) addUse(id, requests, messages, in, out int64) {
	if id <= 0 || s.store == nil {
		return
	}
	s.useMu.Lock()
	defer s.useMu.Unlock()
	if s.use == nil {
		s.use = map[int64]*useHit{}
	}
	hit := s.use[id]
	if hit == nil {
		hit = &useHit{}
		s.use[id] = hit
	}
	hit.requests += requests
	hit.messages += messages
	hit.in += in
	hit.out += out
}

func (s *Server) usageLoop(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			s.flushUse(context.Background())
			return
		case <-tick.C:
			s.flushUse(ctx)
		}
	}
}

// shortcut: usage sits in memory until this 2s flush, so a crash drops that interval.
func (s *Server) flushUse(ctx context.Context) {
	s.useMu.Lock()
	batch := s.use
	s.use = map[int64]*useHit{}
	s.useMu.Unlock()
	if s.store == nil {
		return
	}
	for id, hit := range batch {
		wctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := s.store.AddUsage(wctx, id, hit.requests, hit.messages, hit.in, hit.out)
		cancel()
		if err != nil {
			slog.Warn("usage", "key", id, "err", err)
			s.addUse(id, hit.requests, hit.messages, hit.in, hit.out)
		}
	}
}

func current(r *http.Request) principal {
	p, _ := r.Context().Value(principalKey).(principal)
	return p
}

func (s *Server) indices(w http.ResponseWriter, r *http.Request) {
	by := map[string]market.Quote{}
	for _, q := range s.hub.Snapshot() {
		by[strings.ToUpper(q.Symbol)] = q
	}
	out := make([]market.Quote, 0, len(market.MainIndices))
	for _, sym := range market.MainIndices {
		if q, ok := by[sym]; ok {
			out = append(out, q)
			continue
		}
		out = append(out, market.Quote{Exchange: s.cfg.Exchange, Symbol: sym})
	}
	writeJSON(w, http.StatusOK, map[string]any{"indices": out})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	st := s.hub.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         st.Phoenix,
		"phoenix":    st.Phoenix,
		"symbols":    st.Symbols,
		"last_quote": st.LastQuote,
		"last_error": st.LastError,
		"stale":      st.Stale,
		"backfill":   st.Backfill,
	})
}

func (s *Server) instruments(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	writeJSON(w, http.StatusOK, map[string]any{"instruments": s.hub.Instruments(q.Get("q"), q.Get("kind"))})
}

func (s *Server) quotes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter, err := parseQuoteQuery(q)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rows := filterQuotes(s.hub.Snapshot(), filter, s.hub.Kinds())
	sortQuotes(rows, q.Get("sort"), q.Get("dir"))
	limit := queryInt(q.Get("limit"), 500)
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{"quotes": rows})
}

func (s *Server) quote(w http.ResponseWriter, r *http.Request) {
	q, ok := s.hub.Quote(r.PathValue("symbol"))
	if !ok {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	writeJSON(w, http.StatusOK, q)
}

func (s *Server) bars(w http.ResponseWriter, r *http.Request) {
	symbol := r.PathValue("symbol")
	interval := r.URL.Query().Get("interval")
	if interval == "" {
		interval = "1d"
	}
	if interval != "1d" && interval != "1m" {
		writeErr(w, http.StatusBadRequest, "interval must be 1d or 1m")
		return
	}
	from, err := queryTime(r.URL.Query().Get("from"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "from must be RFC3339")
		return
	}
	to, err := queryTime(r.URL.Query().Get("to"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "to must be RFC3339")
		return
	}
	ex, sym, err := ingest.ParseSymbol(symbol, s.cfg.Exchange)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var stored []market.Bar
	if s.store != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		stored, err = s.store.ListBars(ctx, ex, sym, interval, from, to)
		cancel()
		if err != nil {
			slog.Warn("list bars", "err", err)
			writeErr(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	merged := mergeBars(stored, s.hub.Bars(symbol, interval), from, to)
	writeJSON(w, http.StatusOK, map[string]any{"bars": merged})
}

func (s *Server) trades(w http.ResponseWriter, r *http.Request) {
	symbol := r.PathValue("symbol")
	limit := queryInt(r.URL.Query().Get("limit"), 50)
	if limit > 500 {
		limit = 500
	}
	ex, sym, err := ingest.ParseSymbol(symbol, s.cfg.Exchange)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var stored []market.Trade
	if s.store != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		stored, err = s.store.ListTrades(ctx, ex, sym, limit)
		cancel()
		if err != nil {
			slog.Warn("list trades", "err", err)
			writeErr(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"trades": mergeTrades(s.hub.Trades(symbol, limit), stored, limit)})
}

func (s *Server) book(w http.ResponseWriter, r *http.Request) {
	symbol := r.PathValue("symbol")
	if book, ok := s.hub.Book(symbol); ok {
		writeJSON(w, http.StatusOK, book)
		return
	}
	if s.store != nil {
		ex, sym, err := ingest.ParseSymbol(symbol, s.cfg.Exchange)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		book, ok, err := s.store.GetBook(ctx, ex, sym)
		cancel()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "book lookup failed")
			return
		}
		if ok {
			writeJSON(w, http.StatusOK, book)
			return
		}
	}
	writeErr(w, http.StatusNotFound, "not found")
}

func (s *Server) pin(w http.ResponseWriter, r *http.Request) {
	if err := s.hub.PinRest(r.PathValue("symbol")); err != nil {
		if errors.Is(err, ingest.ErrCap) {
			writeErr(w, http.StatusTooManyRequests, err.Error())
			return
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) unpin(w http.ResponseWriter, r *http.Request) {
	if err := s.hub.UnpinRest(r.PathValue("symbol")); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	keyID := current(r).KeyID
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"*"}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	client := &ingest.Client{Send: make(chan []byte, ingest.ClientSendCap)}
	s.hub.AddClient(client)
	defer s.hub.DropClient(client)

	snap := mustJSON(map[string]any{"type": "snapshot", "app": "borsax", "quotes": s.hub.Snapshot()})
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	err = conn.Write(ctx, websocket.MessageText, snap)
	cancel()
	if err != nil {
		return
	}
	if keyID > 0 {
		s.addUse(keyID, 1, 1, 0, int64(len(snap)))
	}

	errc := make(chan error, 1)
	go func() {
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				errc <- err
				return
			}
			if keyID > 0 {
				s.addUse(keyID, 0, 1, int64(len(data)), 0)
			}
			s.onWS(client, data)
		}
	}()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-errc:
			return
		case msg := <-client.Send:
			wctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			err := conn.Write(wctx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				return
			}
			if keyID > 0 {
				s.addUse(keyID, 0, 1, 0, int64(len(msg)))
			}
		}
	}
}

func (s *Server) onWS(client *ingest.Client, data []byte) {
	var msg struct {
		Action   string   `json:"action"`
		Symbol   string   `json:"symbol"`
		Channels []string `json:"channels"`
	}
	if json.Unmarshal(data, &msg) != nil {
		send(client, mustJSON(map[string]any{"type": "error", "error": "bad message"}))
		return
	}
	switch msg.Action {
	case "ping":
		send(client, mustJSON(map[string]any{"type": "pong"}))
	case "snapshot":
		send(client, mustJSON(map[string]any{"type": "snapshot", "app": "borsax", "quotes": s.hub.Snapshot()}))
	case "subscribe":
		if err := s.hub.PinClient(client, msg.Symbol, msg.Channels); err != nil {
			send(client, mustJSON(map[string]any{"type": "error", "error": err.Error()}))
		}
	case "unsubscribe":
		s.hub.UnpinClient(client, msg.Symbol)
	default:
		send(client, mustJSON(map[string]any{"type": "error", "error": "unknown action"}))
	}
}

func send(c *ingest.Client, msg []byte) {
	select {
	case c.Send <- msg:
	default:
	}
}

type quoteQuery struct {
	text      string
	kind      string
	minPrice  *float64
	maxPrice  *float64
	minChange *float64
	maxChange *float64
	minPct    *float64
	maxPct    *float64
	minVolume *float64
}

func filterQuotes(rows []market.Quote, q quoteQuery, kinds map[string]string) []market.Quote {
	text := strings.ToUpper(strings.TrimSpace(q.text))
	kind := strings.ToLower(strings.TrimSpace(q.kind))
	out := []market.Quote{}
	for _, row := range rows {
		if text != "" && !strings.Contains(strings.ToUpper(row.Symbol), text) && !strings.Contains(strings.ToUpper(row.Name), text) {
			continue
		}
		if kind != "" {
			got := kinds[row.Exchange+"~"+row.Symbol]
			if got == "" {
				got = "equity"
			}
			if got != kind {
				continue
			}
		}
		if !inBand(row.Last, q.minPrice, q.maxPrice) || !inBand(row.Change, q.minChange, q.maxChange) || !inBand(row.PctChange, q.minPct, q.maxPct) || !inBand(row.Volume, q.minVolume, nil) {
			continue
		}
		out = append(out, row)
	}
	return out
}

func inBand(v, min, max *float64) bool {
	if min == nil && max == nil {
		return true
	}
	if v == nil {
		return false
	}
	if min != nil && *v < *min {
		return false
	}
	if max != nil && *v > *max {
		return false
	}
	return true
}

func sortQuotes(rows []market.Quote, key, dir string) {
	if key == "" {
		key = "pct_change"
	}
	desc := dir != "asc"
	sort.Slice(rows, func(i, j int) bool {
		if key == "symbol" {
			if desc {
				return rows[i].Symbol > rows[j].Symbol
			}
			return rows[i].Symbol < rows[j].Symbol
		}
		av, aok := sortNum(rows[i], key)
		bv, bok := sortNum(rows[j], key)
		if aok != bok {
			return aok
		}
		if !aok || av == bv {
			return false
		}
		if desc {
			return av > bv
		}
		return av < bv
	})
}

func sortNum(q market.Quote, key string) (float64, bool) {
	var p *float64
	switch key {
	case "volume":
		p = q.Volume
	case "change":
		p = q.Change
	case "price":
		p = q.Last
	default:
		p = q.PctChange
	}
	if p == nil {
		return 0, false
	}
	return *p, true
}

func floatOr(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}

func mergeBars(stored, hot []market.Bar, from, to time.Time) []market.Bar {
	by := map[int64]market.Bar{}
	for _, b := range stored {
		by[b.Bucket.UTC().Unix()] = b
	}
	for _, b := range hot {
		if !from.IsZero() && b.Bucket.Before(from) {
			continue
		}
		if !to.IsZero() && b.Bucket.After(to) {
			continue
		}
		by[b.Bucket.UTC().Unix()] = b
	}
	out := make([]market.Bar, 0, len(by))
	for _, b := range by {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bucket.Before(out[j].Bucket) })
	return out
}

func tradeKey(t market.Trade) string {
	if t.Seq != nil {
		return "seq:" + strconv.FormatInt(*t.Seq, 10)
	}
	return t.TS.UTC().Format(time.RFC3339Nano) + "|" + t.Side + "|" +
		strconv.FormatFloat(floatOr(t.Price), 'f', -1, 64) + "|" +
		strconv.FormatFloat(floatOr(t.Size), 'f', -1, 64)
}

func mergeTrades(hot, stored []market.Trade, limit int) []market.Trade {
	seen := map[string]int{}
	out := []market.Trade{}
	for _, t := range hot {
		seen[tradeKey(t)]++
		out = append(out, t)
	}
	for _, t := range stored {
		key := tradeKey(t)
		if seen[key] > 0 {
			seen[key]--
			continue
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TS.After(out[j].TS) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func queryInt(v string, fallback int) int {
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

func parseQuoteQuery(q url.Values) (quoteQuery, error) {
	out := quoteQuery{text: q.Get("q"), kind: q.Get("kind")}
	fields := []struct {
		key string
		dst **float64
	}{
		{"min_price", &out.minPrice},
		{"max_price", &out.maxPrice},
		{"min_change", &out.minChange},
		{"max_change", &out.maxChange},
		{"min_pct", &out.minPct},
		{"max_pct", &out.maxPct},
		{"min_volume", &out.minVolume},
	}
	for _, field := range fields {
		n, err := queryFloat(q.Get(field.key))
		if err != nil {
			return quoteQuery{}, errors.New(field.key + " must be a number")
		}
		*field.dst = n
	}
	return out, nil
}

func queryFloat(v string) (*float64, error) {
	if v == "" {
		return nil, nil
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func queryTime(v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339, v)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
