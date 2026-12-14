package api

import (
	"encoding/json"
	"net/http"
	"strconv"

	"borsax/internal/ingest"
	"borsax/internal/market"
)

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"alerts": s.hub.Rules()})
}

func (s *Server) createAlert(w http.ResponseWriter, r *http.Request) {
	var in market.AlertRule
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rule, err := s.hub.AddRule(r.Context(), in)
	if err != nil {
		if ingest.IsRuleInput(err) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, rule)
}

func (s *Server) deleteAlert(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	if s.store != nil {
		if err := s.store.DeleteAlert(r.Context(), id); err != nil {
			writeStoreErr(w, err)
			return
		}
	}
	s.hub.DeleteRule(id)
	w.WriteHeader(http.StatusNoContent)
}
