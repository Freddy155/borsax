package ingest

import (
	"context"
	"log/slog"
	"time"

	"borsax/internal/market"
	"borsax/internal/mubasher"
)

func (h *Hub) setTrade(conn *mubasher.TradeConn) {
	h.mu.Lock()
	h.trade = conn
	h.mu.Unlock()
}

func (h *Hub) clearTrade(conn *mubasher.TradeConn) {
	h.mu.Lock()
	if h.trade == conn {
		h.trade = nil
	}
	h.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// pullPortfolios imports on the login socket. A failure leaves the previous book and the price feed up.
func (h *Hub) pullPortfolios(ctx context.Context, conn *mubasher.TradeConn) {
	books, err := conn.FetchBooks()
	if err != nil {
		slog.Warn("portfolio import", "err", err)
		return
	}
	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := h.saveBooks(wctx, books); err != nil {
		slog.Warn("portfolio persist", "err", err)
	}
}

// ImportPortfolios refreshes holdings on the live login socket. It does not open another login.
func (h *Hub) ImportPortfolios(ctx context.Context) error {
	h.mu.RLock()
	conn := h.trade
	h.mu.RUnlock()
	if conn == nil {
		return ErrPriceDown
	}
	books, err := conn.FetchBooks()
	if err != nil {
		return err
	}
	return h.saveBooks(ctx, books)
}

// shortcut: an empty account list does not wipe stored holdings, in case PORTFLS was missing.
func (h *Hub) saveBooks(ctx context.Context, books []market.Portfolio) error {
	if h.store == nil || len(books) == 0 {
		return nil
	}
	return h.store.ReplacePortfolios(ctx, books)
}
