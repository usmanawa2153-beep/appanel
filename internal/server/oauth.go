package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/store"
)

// OAuth 2.1 for MCP: AI apps register themselves, send the person to the
// panel to approve (after they sign in), and get short-lived access tokens
// plus a rotating refresh token. PKCE (S256) is required. A person can
// disconnect any app at any time from their Account page, which deletes the
// grant and ends its tokens at once.

const (
	oauthAccessPrefix  = "apo_"
	oauthRefreshPrefix = "apr_"
	accessTTL          = time.Hour
	refreshTTL         = 30 * 24 * time.Hour
	codeTTL            = 5 * time.Minute
)

type authCode struct {
	userID                        int64
	clientID, redirect, challenge string
	scope                         string
	exp                           time.Time
}

type codeBox struct {
	mu sync.Mutex
	m  map[string]authCode
}

func (c *codeBox) put(code string, a authCode) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]authCode{}
	}
	for k, v := range c.m {
		if time.Now().After(v.exp) {
			delete(c.m, k)
		}
	}
	c.m[code] = a
}

// take removes and returns a code: each one works once.
func (c *codeBox) take(code string) (authCode, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.m[code]
	delete(c.m, code)
	return a, ok && time.Now().Before(a.exp)
}

func randTok(prefix string) string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

func (s *Server) issuer(r *http.Request) string {
	return "https://" + s.publicHost(r) + s.cfg.SecretPath
}

func (s *Server) registerOAuth(mux *http.ServeMux) {
	for _, m := range []string{"POST", "OPTIONS"} {
		mux.HandleFunc(m+" /oauth/register", s.oauthPublic(s.handleOAuthRegister))
		mux.HandleFunc(m+" /oauth/token", s.oauthPublic(s.handleOAuthToken))
	}
	mux.HandleFunc("GET /oauth/authorize", s.handleOAuthAuthorize)
	for _, m := range []string{"GET", "OPTIONS"} {
		mux.HandleFunc(m+" /.well-known/oauth-authorization-server", s.oauthPublic(s.handleASMetadata))
		mux.HandleFunc(m+" /.well-known/openid-configuration", s.oauthPublic(s.handleASMetadata))
		mux.HandleFunc(m+" /.well-known/oauth-protected-resource", s.oauthPublic(s.handlePRMetadata))
	}
	mux.HandleFunc("GET /api/oauth/authorize-info", s.authed(s.handleOAuthInfo))
	mux.HandleFunc("POST /api/oauth/approve", s.authed(s.handleOAuthApprove))
	mux.HandleFunc("GET /api/oauth/grants", s.authed(s.handleGrantList))
	mux.HandleFunc("DELETE /api/oauth/grants/{id}", s.authed(s.handleGrantDelete))
}

// oauthPublic serves the unauthenticated OAuth endpoints: only on the panel's
// domain over HTTPS, with CORS so browser-based clients can read them.
func (s *Server) oauthPublic(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ok, _ := s.mcpGate(r); !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, MCP-Protocol-Version")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next(w, r)
	}
}

// wellKnown answers the discovery URLs that live at the domain root. They
// only exist with the secret path in them, so scanning the domain reveals
// nothing.
func (s *Server) wellKnown(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	prefix := s.cfg.SecretPath
	switch p {
	case "/.well-known/oauth-protected-resource" + prefix + "/mcp":
		s.oauthPublic(s.handlePRMetadata)(w, r)
	case "/.well-known/oauth-authorization-server" + prefix, "/.well-known/openid-configuration" + prefix:
		s.oauthPublic(s.handleASMetadata)(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) handlePRMetadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 s.mcpURL(r),
		"authorization_servers":    []string{s.issuer(r)},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         []string{"mcp", "mcp:read"},
	})
}

func (s *Server) handleASMetadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         s.issuer(r),
		"authorization_endpoint":                         s.issuer(r) + "/oauth/authorize",
		"token_endpoint":                                 s.issuer(r) + "/oauth/token",
		"registration_endpoint":                          s.issuer(r) + "/oauth/register",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"scopes_supported":                               []string{"mcp", "mcp:read"},
		"authorization_response_iss_parameter_supported": true,
	})
}

var customSchemeRe = regexp.MustCompile(`^[a-z][a-z0-9+.-]{1,30}$`)

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || len(raw) > 512 || u.Scheme == "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return u.Host != "" && u.User == nil
	case "http":
		return isLoopback(u.Hostname())
	case "javascript", "data", "file", "vbscript", "about", "blob", "ftp":
		return false
	}
	return customSchemeRe.MatchString(u.Scheme)
}

// redirectMatches compares exactly, except that a loopback address may use any
// port (desktop apps pick a free one at random).
func redirectMatches(registered []string, got string) bool {
	g, err := url.Parse(got)
	if err != nil {
		return false
	}
	for _, reg := range registered {
		if reg == got {
			return true
		}
		r, err := url.Parse(reg)
		if err != nil {
			continue
		}
		if r.Scheme == "http" && g.Scheme == "http" && isLoopback(r.Hostname()) && isLoopback(g.Hostname()) &&
			r.Hostname() == g.Hostname() && r.Path == g.Path && r.RawQuery == g.RawQuery {
			return true
		}
	}
	return false
}

func cleanName(n string) string {
	var b strings.Builder
	for _, r := range n {
		if r >= 32 && r != 127 && r != '<' && r != '>' {
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if len(out) > 80 {
		out = out[:80]
	}
	if out == "" {
		out = "AI app"
	}
	return out
}

func oauthErr(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]any{"error": code, "error_description": desc})
}

func (s *Server) handleOAuthRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		oauthErr(w, http.StatusMethodNotAllowed, "invalid_request", "POST only")
		return
	}
	var in struct {
		Name         string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if !decode(w, r, 16<<10, &in) {
		return
	}
	if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > 5 {
		oauthErr(w, http.StatusBadRequest, "invalid_redirect_uri", "send 1 to 5 redirect_uris")
		return
	}
	for _, u := range in.RedirectURIs {
		if !validRedirect(u) {
			oauthErr(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uri must be https, a localhost address or an app scheme")
			return
		}
	}
	c := store.OAuthClient{ID: randTok("apc_")[:36], Name: cleanName(in.Name), RedirectURIs: in.RedirectURIs, CreatedAt: time.Now().UTC()}
	if err := s.st.AddOAuthClient(c); err != nil {
		oauthErr(w, http.StatusServiceUnavailable, "temporarily_unavailable", "too many registered apps; try again later")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id": c.ID, "client_name": c.Name, "redirect_uris": c.RedirectURIs,
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
		"token_endpoint_auth_method": "none",
	})
}

// authParams are what an app sends to /authorize.
type authParams struct{ clientID, redirect, challenge, method, state, scope string }

func paramsFrom(q url.Values) authParams {
	return authParams{q.Get("client_id"), q.Get("redirect_uri"), q.Get("code_challenge"), q.Get("code_challenge_method"), q.Get("state"), q.Get("scope")}
}

// check validates a request. It reports problems that must NOT be redirected
// back to the app (unknown app, unregistered redirect address).
func (s *Server) checkAuthParams(p authParams) (store.OAuthClient, string) {
	c, ok := s.st.OAuthClientByID(p.clientID)
	if !ok {
		return c, "This app is not registered with the panel."
	}
	if !redirectMatches(c.RedirectURIs, p.redirect) {
		return c, "The return address does not match what this app registered."
	}
	if p.challenge == "" || (p.method != "" && p.method != "S256") {
		return c, "This app did not send a PKCE S256 code challenge."
	}
	return c, ""
}

func (s *Server) handleOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	if ok, why := s.mcpGate(r); !ok {
		http.Error(w, why, http.StatusNotFound)
		return
	}
	q := r.URL.Query()
	if q.Get("response_type") != "code" {
		http.Error(w, "response_type must be code", http.StatusBadRequest)
		return
	}
	if _, bad := s.checkAuthParams(paramsFrom(q)); bad != "" {
		http.Error(w, bad, http.StatusBadRequest)
		return
	}
	// The consent screen is part of the panel UI, so the person signs in first.
	http.Redirect(w, r, s.cfg.SecretPath+"/#/authorize?"+r.URL.RawQuery, http.StatusFound)
}

func (s *Server) handleOAuthInfo(w http.ResponseWriter, r *http.Request) {
	p := paramsFrom(r.URL.Query())
	c, bad := s.checkAuthParams(p)
	if bad != "" {
		writeErr(w, http.StatusBadRequest, bad)
		return
	}
	host := p.redirect
	if u, err := url.Parse(p.redirect); err == nil {
		host = u.Host
		if host == "" {
			host = u.Scheme + "://"
		}
	}
	u := userFrom(r)
	writeJSON(w, http.StatusOK, map[string]any{"client_name": c.Name, "redirect_host": host, "username": u.Username, "role": viewOf(u, u.ID).Role})
}

func redirectBack(base, state string, kv map[string]string) string {
	u, _ := url.Parse(base)
	q := u.Query()
	for k, v := range kv {
		q.Set(k, v)
	}
	if state != "" {
		q.Set("state", state)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Server) handleOAuthApprove(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ClientID  string `json:"client_id"`
		Redirect  string `json:"redirect_uri"`
		Challenge string `json:"code_challenge"`
		State     string `json:"state"`
		ReadOnly  bool   `json:"read_only"`
		Deny      bool   `json:"deny"`
	}
	if !decode(w, r, 16<<10, &in) {
		return
	}
	p := authParams{in.ClientID, in.Redirect, in.Challenge, "S256", in.State, ""}
	c, bad := s.checkAuthParams(p)
	if bad != "" {
		writeErr(w, http.StatusBadRequest, bad)
		return
	}
	iss := s.issuer(r)
	if in.Deny {
		writeJSON(w, http.StatusOK, map[string]any{"redirect": redirectBack(in.Redirect, in.State, map[string]string{"error": "access_denied", "iss": iss})})
		return
	}
	scope := "full"
	if in.ReadOnly {
		scope = "read"
	}
	u := userFrom(r)
	code := randTok("")
	s.codes.put(code, authCode{userID: u.ID, clientID: c.ID, redirect: in.Redirect, challenge: in.Challenge, scope: scope, exp: time.Now().Add(codeTTL)})
	logf("oauth: %s approved %q (%s)", u.Username, c.Name, scope)
	writeJSON(w, http.StatusOK, map[string]any{"redirect": redirectBack(in.Redirect, in.State, map[string]string{"code": code, "iss": iss})})
}

func pkceOK(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}

func (s *Server) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		oauthErr(w, http.StatusMethodNotAllowed, "invalid_request", "POST only")
		return
	}
	if err := r.ParseForm(); err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_request", "bad form")
		return
	}
	// Tokens and codes are 256-bit random values, so guessing them is not a
	// risk; skipping the sign-in throttle also keeps an app with an expired
	// token from locking everyone behind the same address out.
	fail := func(code, desc string) { oauthErr(w, http.StatusBadRequest, code, desc) }
	now := time.Now()
	var g store.OAuthGrant
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		a, ok := s.codes.take(r.PostForm.Get("code"))
		if !ok || a.clientID != r.PostForm.Get("client_id") || a.redirect != r.PostForm.Get("redirect_uri") || !pkceOK(r.PostForm.Get("code_verifier"), a.challenge) {
			fail("invalid_grant", "the code is wrong, expired or already used")
			return
		}
		c, ok := s.st.OAuthClientByID(a.clientID)
		if _, err := s.st.UserByID(a.userID); !ok || err != nil {
			fail("invalid_grant", "the app or person no longer exists")
			return
		}
		g = store.OAuthGrant{UserID: a.userID, ClientID: c.ID, ClientName: c.Name, Scope: a.scope}
	case "refresh_token":
		old, ok := s.st.OAuthGrantByRefresh(hashKey(r.PostForm.Get("refresh_token")))
		if !ok || now.After(old.RefreshExp) || old.ClientID != r.PostForm.Get("client_id") {
			fail("invalid_grant", "the refresh token is invalid or was disconnected")
			return
		}
		g = old
	default:
		oauthErr(w, http.StatusBadRequest, "unsupported_grant_type", "use authorization_code or refresh_token")
		return
	}
	access, refresh := randTok(oauthAccessPrefix), randTok(oauthRefreshPrefix)
	g.AccessHash, g.AccessExp = hashKey(access), now.Add(accessTTL)
	g.RefreshHash, g.RefreshExp = hashKey(refresh), now.Add(refreshTTL)
	var err error
	if g.ID == 0 {
		_, err = s.st.CreateOAuthGrant(g)
	} else {
		err = s.st.UpdateOAuthGrant(g)
	}
	if err != nil {
		oauthErr(w, http.StatusInternalServerError, "server_error", "could not save")
		return
	}
	scope := "mcp"
	if g.Scope == "read" {
		scope = "mcp:read"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": int(accessTTL.Seconds()),
		"refresh_token": refresh, "scope": scope,
	})
}

// oauthAuth authenticates an OAuth access token.
func (s *Server) oauthAuth(w http.ResponseWriter, r *http.Request, tok string) (store.User, bool) {
	g, ok := s.st.OAuthGrantByAccess(hashKey(tok))
	if !ok || time.Now().After(g.AccessExp) {
		writeErr(w, http.StatusUnauthorized, "invalid or expired token")
		return store.User{}, false
	}
	if sessionOnly[r.Pattern] {
		writeErr(w, http.StatusForbidden, "this needs a signed-in browser session")
		return store.User{}, false
	}
	if g.Scope == "read" && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Pattern != "POST /mcp" {
		writeErr(w, http.StatusForbidden, "this connection is read-only")
		return store.User{}, false
	}
	u, err := s.st.UserByID(g.UserID)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "invalid or expired token")
		return store.User{}, false
	}
	s.st.TouchOAuthGrant(g.ID, time.Now())
	return u, true
}

type grantView struct {
	ID       int64     `json:"id"`
	Client   string    `json:"client"`
	Scope    string    `json:"scope"`
	Created  time.Time `json:"created_at"`
	LastUsed time.Time `json:"last_used,omitempty"`
}

func (s *Server) handleGrantList(w http.ResponseWriter, r *http.Request) {
	out := []grantView{}
	for _, g := range s.st.ListOAuthGrants(userFrom(r).ID) {
		out = append(out, grantView{g.ID, g.ClientName, g.Scope, g.CreatedAt, g.LastUsed})
	}
	writeJSON(w, http.StatusOK, map[string]any{"grants": out})
}

func (s *Server) handleGrantDelete(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "connection not found")
		return
	}
	if err := s.st.DeleteOAuthGrant(id, userFrom(r).ID); err != nil {
		writeErr(w, http.StatusNotFound, "connection not found")
		return
	}
	logf("oauth: %s disconnected grant %d", userFrom(r).Username, id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
