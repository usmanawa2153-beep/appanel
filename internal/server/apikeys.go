package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/store"
)

const keyPrefix = "apk_"

func hashKey(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

func bearerFrom(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// sessionOnly lists what an API key can never do, even a full-access one:
// manage keys, sign-in details, the terminal, panel updates and the alert and
// panel settings (which hold other secrets).
var sessionOnly = map[string]bool{
	"POST /api/logout": true, "POST /api/password": true,
	"POST /api/2fa/setup": true, "POST /api/2fa/enable": true, "POST /api/2fa/disable": true,
	"GET /api/terminal": true, "POST /api/update/apply": true,
	"PUT /api/settings": true, "PUT /api/alerts": true, "POST /api/alerts/test/{channel}": true,
	"GET /api/ai": true, "PUT /api/ai": true, "POST /api/ai/test": true, "POST /api/ai/chat": true,
	"GET /api/users": true, "POST /api/users": true, "PUT /api/users/{id}": true, "DELETE /api/users/{id}": true,
	"GET /api/oauth/authorize-info": true, "POST /api/oauth/approve": true, "GET /api/oauth/grants": true, "DELETE /api/oauth/grants/{id}": true,
	"GET /api/keys": true, "POST /api/keys": true, "DELETE /api/keys/{id}": true,
}

// keyAuth authenticates a request that carries an API key. It reports the
// user the key belongs to, or writes the error response itself.
func (s *Server) keyAuth(w http.ResponseWriter, r *http.Request, tok string) (store.User, bool) {
	ip := s.clientIP(r)
	if s.throttled(w, ip) {
		return store.User{}, false
	}
	if strings.HasPrefix(tok, oauthAccessPrefix) {
		return s.oauthAuth(w, r, tok)
	}
	k, ok := s.st.APIKeyByHash(hashKey(tok))
	if !ok || !strings.HasPrefix(tok, keyPrefix) {
		s.lim.Fail(ip)
		writeErr(w, http.StatusUnauthorized, "invalid API key")
		return store.User{}, false
	}
	if sessionOnly[r.Pattern] {
		writeErr(w, http.StatusForbidden, "this needs a signed-in browser session, not an API key")
		return store.User{}, false
	}
	// MCP carries reads as POSTs; its forwarded calls are checked one by one.
	if k.Scope == "read" && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Pattern != "POST /mcp" {
		writeErr(w, http.StatusForbidden, "this API key is read-only")
		return store.User{}, false
	}
	u, err := s.st.UserByID(k.OwnerID)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "invalid API key")
		return store.User{}, false
	}
	s.st.TouchAPIKey(k.ID, time.Now())
	return u, true
}

func withUser(r *http.Request, u store.User) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), ctxKey{}, u))
}

type keyView struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	Prefix   string    `json:"prefix"`
	Scope    string    `json:"scope"`
	Created  time.Time `json:"created_at"`
	LastUsed time.Time `json:"last_used,omitempty"`
}

func (s *Server) registerKeys(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/keys", s.authed(s.handleKeyList))
	mux.HandleFunc("POST /api/keys", s.authed(s.handleKeyCreate))
	mux.HandleFunc("DELETE /api/keys/{id}", s.authed(s.handleKeyDelete))
}

func (s *Server) handleKeyList(w http.ResponseWriter, r *http.Request) {
	out := []keyView{}
	for _, k := range s.st.ListAPIKeys() {
		out = append(out, keyView{k.ID, k.Name, k.Prefix, k.Scope, k.CreatedAt, k.LastUsed})
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": out})
}

func (s *Server) handleKeyCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name  string `json:"name"`
		Scope string `json:"scope"`
	}
	if !decode(w, r, maxJSON, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 60 || strings.ContainsAny(in.Name, "\r\n\x00") {
		writeErr(w, http.StatusBadRequest, "give the key a name (60 characters at most), for example “CI deploy”")
		return
	}
	if in.Scope != "full" && in.Scope != "read" {
		writeErr(w, http.StatusBadRequest, "scope must be full or read")
		return
	}
	if len(s.st.ListAPIKeys()) >= 50 {
		writeErr(w, http.StatusBadRequest, "50 keys is the limit; revoke one you no longer use")
		return
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not make a key")
		return
	}
	tok := keyPrefix + hex.EncodeToString(b)
	k, err := s.st.CreateAPIKey(store.APIKey{OwnerID: userFrom(r).ID, Name: in.Name, Prefix: tok[:8], Hash: hashKey(tok), Scope: in.Scope})
	if err != nil {
		logf("save api key: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not save the key")
		return
	}
	logf("api key %q (%s) created by %s", k.Name, k.Scope, userFrom(r).Username)
	writeJSON(w, http.StatusCreated, map[string]any{"key": tok, "id": k.ID, "name": k.Name, "scope": k.Scope})
}

func (s *Server) handleKeyDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || s.st.DeleteAPIKey(id) != nil {
		writeErr(w, http.StatusNotFound, "key not found")
		return
	}
	logf("api key %d revoked by %s", id, userFrom(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
