package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"borsax/internal/ingest"
	"borsax/internal/store"
)

const maxWatchSymbols = 200

func (s *Server) listWatchlists(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	lists, err := s.store.ListWatchlists(r.Context())
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if lists == nil {
		lists = []store.Watchlist{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"watchlists": lists})
}

func (s *Server) createWatchlist(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	name, rows, ok := s.readWatchlist(w, r)
	if !ok {
		return
	}
	list, err := s.store.SaveWatchlist(r.Context(), 0, name, rows)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, list)
}

func (s *Server) getWatchlist(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	list, err := s.store.Watchlist(r.Context(), id)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) putWatchlist(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name, rows, ok := s.readWatchlist(w, r)
	if !ok {
		return
	}
	list, err := s.store.SaveWatchlist(r.Context(), id, name, rows)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) deleteWatchlist(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteWatchlist(r.Context(), id); err != nil {
		writeStoreErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) readWatchlist(w http.ResponseWriter, r *http.Request) (string, [][2]string, bool) {
	var in struct {
		Name    string   `json:"name"`
		Symbols []string `json:"symbols"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return "", nil, false
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		writeErr(w, http.StatusBadRequest, "name is required")
		return "", nil, false
	}
	if len(in.Symbols) > maxWatchSymbols {
		writeErr(w, http.StatusBadRequest, "too many symbols")
		return "", nil, false
	}
	seen := map[string]struct{}{}
	rows := make([][2]string, 0, len(in.Symbols))
	for _, raw := range in.Symbols {
		ex, sym, err := ingest.ParseSymbol(raw, s.cfg.Exchange)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return "", nil, false
		}
		key := ex + "~" + sym
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		rows = append(rows, [2]string{ex, sym})
	}
	return name, rows, true
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return 0, false
	}
	return id, true
}
