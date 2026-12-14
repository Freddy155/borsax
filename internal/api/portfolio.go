package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"borsax/internal/ingest"
	"borsax/internal/market"
	"borsax/internal/store"
)

func (s *Server) listPortfolios(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	rows, err := s.store.ListPortfolios(r.Context())
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if rows == nil {
		rows = []store.PortfolioSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"portfolios": rows})
}

func (s *Server) portfolioHoldings(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	book, err := s.store.Portfolio(r.Context(), r.PathValue("account"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	lines, totals := s.valueBook(book)
	if lines == nil {
		lines = []market.StatementLine{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sec_acc_num": book.Account,
		"status":      book.Status,
		"imported_at": book.ImportedAt,
		"holdings":    lines,
		"totals":      totals,
	})
}

func (s *Server) importPortfolios(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	err := s.hub.ImportPortfolios(r.Context())
	if errors.Is(err, ingest.ErrPriceDown) {
		writeErr(w, http.StatusServiceUnavailable, "price session down")
		return
	}
	if err != nil {
		slog.Error("portfolio import", "err", err)
		writeErr(w, http.StatusServiceUnavailable, "portfolio import failed")
		return
	}
	s.listPortfolios(w, r)
}

func (s *Server) createStatement(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	account, ok := s.statementAccount(w, r)
	if !ok {
		return
	}
	book, err := s.store.Portfolio(r.Context(), account)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	lines, totals := s.valueBook(book)
	row, err := s.store.InsertStatement(r.Context(), book.Account, time.Now().UTC(), book.ImportedAt, lines, totals)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, store.StatementMeta{ID: row.ID, Account: row.Account, AsOf: row.AsOf})
}

func (s *Server) listStatements(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	rows, err := s.store.ListStatements(r.Context())
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if rows == nil {
		rows = []store.StatementMeta{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"statements": rows})
}

func (s *Server) statementPDF(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	row, err := s.store.Statement(r.Context(), id)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	pdf, err := renderStatement(row)
	if err != nil {
		slog.Error("statement pdf", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="holdings-`+pdfAccount(row.Account)+`.pdf"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pdf)
}

func (s *Server) statementAccount(w http.ResponseWriter, r *http.Request) (string, bool) {
	var in struct {
		Account string `json:"sec_acc_num"`
	}
	err := json.NewDecoder(r.Body).Decode(&in)
	if err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "bad json")
		return "", false
	}
	account := strings.TrimSpace(in.Account)
	if account != "" {
		return account, true
	}
	rows, err := s.store.ListPortfolios(r.Context())
	if err != nil {
		writeStoreErr(w, err)
		return "", false
	}
	if len(rows) == 1 {
		return rows[0].Account, true
	}
	if len(rows) == 0 {
		writeErr(w, http.StatusNotFound, "not found")
		return "", false
	}
	writeErr(w, http.StatusBadRequest, "sec_acc_num is required")
	return "", false
}

func (s *Server) valueBook(book market.Portfolio) ([]market.StatementLine, market.StatementTotals) {
	return market.ValueHoldings(book.Holdings, func(exchange, symbol string) *float64 {
		quote, ok := s.hub.Quote(exchange + "~" + symbol)
		if !ok || quote.Last == nil {
			return nil
		}
		return quote.Last
	})
}
