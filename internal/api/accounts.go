package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"borsax/internal/store"
)

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	if s.store == nil {
		writeErr(w, http.StatusServiceUnavailable, "store unavailable")
		return
	}
	token, err := s.store.Login(r.Context(), in.Username, in.Password)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token": token.Secret, "token_id": token.ID, "expires_at": token.ExpiresAt,
	})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	name, err := s.store.AdminName(r.Context())
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"username": name})
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	var in struct {
		Name      string     `json:"name"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil && err.Error() != "EOF" {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "api"
	}
	if utf8.RuneCountInString(name) > 64 {
		writeErr(w, http.StatusBadRequest, "name is too long")
		return
	}
	if in.ExpiresAt != nil && !in.ExpiresAt.After(time.Now()) {
		writeErr(w, http.StatusBadRequest, "expires_at must be in the future")
		return
	}
	token, err := s.store.CreateKey(r.Context(), name, in.ExpiresAt)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, keyCreated(token))
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	tokens, err := s.store.ListKeys(r.Context())
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	out := make([]map[string]any, 0, len(tokens))
	for _, token := range tokens {
		out = append(out, keyView(token))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": out})
}

func (s *Server) getToken(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	token, err := s.store.Key(r.Context(), id)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	view := keyView(token)
	view["daily"] = token.Daily
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) patchToken(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	var raw struct {
		ExpiresAt json.RawMessage `json:"expires_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	if len(raw.ExpiresAt) == 0 {
		writeErr(w, http.StatusBadRequest, "expires_at is required")
		return
	}
	var expires *time.Time
	if string(raw.ExpiresAt) != "null" {
		var at time.Time
		if json.Unmarshal(raw.ExpiresAt, &at) != nil || at.IsZero() {
			writeErr(w, http.StatusBadRequest, "expires_at must be RFC3339 or null")
			return
		}
		expires = &at
	}
	if err := s.store.SetKeyExpiry(r.Context(), id, expires); err != nil {
		writeStoreErr(w, err)
		return
	}
	token, err := s.store.Key(r.Context(), id)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, keyView(token))
}

func (s *Server) deleteToken(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	if err := s.store.DeleteKey(r.Context(), id); err != nil {
		writeStoreErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getMail(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	m, ok, err := s.store.MailSettings(r.Context())
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if !ok {
		m = store.MailSettings{
			Transport: s.cfg.MailTransport, SMTPHost: s.cfg.SMTPHost, SMTPPort: s.cfg.SMTPPort,
			SMTPUser: s.cfg.SMTPUser, SMTPPassword: s.cfg.SMTPPassword, MailFrom: s.cfg.MailFrom, ResendKey: s.cfg.ResendAPIKey,
		}
		if m.Transport == "" {
			m.Transport = "off"
		}
		if m.SMTPPort == "" {
			m.SMTPPort = "587"
		}
	}
	writeJSON(w, http.StatusOK, mailView(m))
}

func (s *Server) putMail(w http.ResponseWriter, r *http.Request) {
	if !s.hasStore(w) {
		return
	}
	var in struct {
		Transport    string  `json:"transport"`
		SMTPHost     string  `json:"smtp_host"`
		SMTPPort     string  `json:"smtp_port"`
		SMTPUser     string  `json:"smtp_user"`
		SMTPPassword *string `json:"smtp_password"`
		MailFrom     string  `json:"mail_from"`
		ResendKey    *string `json:"resend_api_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return
	}
	transport := strings.ToLower(strings.TrimSpace(in.Transport))
	if transport != "off" && transport != "smtp" && transport != "resend" {
		writeErr(w, http.StatusBadRequest, "transport must be off, smtp, or resend")
		return
	}
	prev, _, err := s.store.MailSettings(r.Context())
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	m := store.MailSettings{
		Transport: transport, SMTPHost: strings.TrimSpace(in.SMTPHost), SMTPPort: strings.TrimSpace(in.SMTPPort),
		SMTPUser: strings.TrimSpace(in.SMTPUser), MailFrom: strings.TrimSpace(in.MailFrom),
		SMTPPassword: prev.SMTPPassword, ResendKey: prev.ResendKey,
	}
	if m.SMTPPort == "" {
		m.SMTPPort = "587"
	}
	if in.SMTPPassword != nil && *in.SMTPPassword != "" {
		m.SMTPPassword = *in.SMTPPassword
	}
	if in.ResendKey != nil && *in.ResendKey != "" {
		m.ResendKey = *in.ResendKey
	}
	if transport == "smtp" && (m.SMTPHost == "" || m.MailFrom == "") {
		writeErr(w, http.StatusBadRequest, "smtp_host and mail_from are required")
		return
	}
	if transport == "resend" && (m.MailFrom == "" || m.ResendKey == "") {
		writeErr(w, http.StatusBadRequest, "mail_from and resend_api_key are required")
		return
	}
	if err := s.store.SaveMailSettings(r.Context(), m); err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mailView(m))
}

func (s *Server) hasStore(w http.ResponseWriter) bool {
	if s.store == nil {
		writeErr(w, http.StatusServiceUnavailable, "store unavailable")
		return false
	}
	return true
}

func keyCreated(token store.Token) map[string]any {
	view := keyView(token)
	view["token"] = token.Secret
	return view
}

func keyView(token store.Token) map[string]any {
	return map[string]any{
		"id": token.ID, "name": token.Name, "created_at": token.CreatedAt,
		"expires_at": token.ExpiresAt, "last_used_at": token.LastUsed,
		"request_count": token.Requests, "ws_messages": token.Messages,
		"bytes_in": token.BytesIn, "bytes_out": token.BytesOut,
	}
}

func mailView(m store.MailSettings) map[string]any {
	return map[string]any{
		"transport":          m.Transport,
		"smtp_host":          m.SMTPHost,
		"smtp_port":          m.SMTPPort,
		"smtp_user":          m.SMTPUser,
		"mail_from":          m.MailFrom,
		"smtp_password_set":  m.SMTPPassword != "",
		"resend_api_key_set": m.ResendKey != "",
	}
}

func writeStoreErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "already exists")
	default:
		slog.Error("store", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
	}
}
