package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestOAuthFlow(t *testing.T) {
	var srv *Server
	e := newEnvWith(t, func(s *Server) { srv = s })
	ck := e.login()
	srv.cfg.PanelDomain = "panel.example.com"
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	do := func(method, path string, form url.Values, js any, cookie *http.Cookie, bearer string) (int, []byte, http.Header) {
		t.Helper()
		var body io.Reader
		ct := ""
		switch {
		case form != nil:
			body, ct = strings.NewReader(form.Encode()), "application/x-www-form-urlencoded"
		case js != nil:
			b, _ := json.Marshal(js)
			body, ct = strings.NewReader(string(b)), "application/json"
		}
		req, _ := http.NewRequest(method, e.ts.URL+secret+path, body)
		req.Host = "panel.example.com"
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set(csrfHeader, "1")
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		res, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b, res.Header
	}
	js := func(b []byte) map[string]any { var m map[string]any; _ = json.Unmarshal(b, &m); return m }

	// Discovery lives at the root and needs the secret in the URL.
	req, _ := http.NewRequest("GET", e.ts.URL+"/.well-known/oauth-authorization-server"+secret, nil)
	req.Host, req.Header = "panel.example.com", http.Header{"X-Forwarded-Proto": {"https"}}
	res, _ := hc.Do(req)
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(b), "/oauth/token") || !strings.Contains(string(b), "S256") {
		t.Fatalf("AS metadata = %d %s", res.StatusCode, b)
	}
	req, _ = http.NewRequest("GET", e.ts.URL+"/.well-known/oauth-authorization-server", nil)
	req.Host, req.Header = "panel.example.com", http.Header{"X-Forwarded-Proto": {"https"}}
	if res, _ = hc.Do(req); res.StatusCode != 404 {
		t.Errorf("bare well-known leaks: %d", res.StatusCode)
	}
	res.Body.Close()

	// Register an app. Bad redirects are refused.
	if c, _, _ := do("POST", "/oauth/register", nil, map[string]any{"client_name": "x", "redirect_uris": []string{"javascript:alert(1)"}}, nil, ""); c != 400 {
		t.Errorf("javascript redirect = %d", c)
	}
	if c, _, _ := do("POST", "/oauth/register", nil, map[string]any{"client_name": "x", "redirect_uris": []string{"http://evil.example/cb"}}, nil, ""); c != 400 {
		t.Errorf("plain http redirect = %d", c)
	}
	c, b, _ := do("POST", "/oauth/register", nil, map[string]any{"client_name": "Claude", "redirect_uris": []string{"http://localhost:5555/callback"}}, nil, "")
	reg := js(b)
	clientID, _ := reg["client_id"].(string)
	if c != 201 || clientID == "" {
		t.Fatalf("register = %d %s", c, b)
	}

	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {"http://localhost:6789/callback"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}, "state": {"st"}}

	// Loopback ports may differ; the page sends the person to the sign-in/consent UI.
	c, _, hdr := do("GET", "/oauth/authorize?"+q.Encode(), nil, nil, nil, "")
	if c != http.StatusFound || !strings.Contains(hdr.Get("Location"), "#/authorize?") {
		t.Fatalf("authorize = %d %q", c, hdr.Get("Location"))
	}
	bad := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {"https://evil.example/cb"}, "code_challenge": {challenge}}
	if c, _, _ := do("GET", "/oauth/authorize?"+bad.Encode(), nil, nil, nil, ""); c != 400 {
		t.Errorf("foreign redirect = %d", c)
	}

	// Consent needs a signed-in session.
	approve := map[string]any{"client_id": clientID, "redirect_uri": "http://localhost:6789/callback", "code_challenge": challenge, "state": "st", "read_only": false}
	if c, _, _ := do("POST", "/api/oauth/approve", nil, approve, nil, ""); c != 401 {
		t.Errorf("anonymous approve = %d", c)
	}
	c, b, _ = do("POST", "/api/oauth/approve", nil, approve, ck, "")
	back, _ := js(b)["redirect"].(string)
	u, _ := url.Parse(back)
	code := u.Query().Get("code")
	if c != 200 || code == "" || u.Query().Get("state") != "st" || u.Host != "localhost:6789" {
		t.Fatalf("approve = %d %s", c, b)
	}

	token := func(f url.Values) (int, map[string]any) {
		c, b, _ := do("POST", "/oauth/token", f, nil, nil, "")
		return c, js(b)
	}
	// Wrong verifier burns the code.
	if c, _ := token(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID}, "redirect_uri": {"http://localhost:6789/callback"}, "code_verifier": {strings.Repeat("x", 50)}}); c != 400 {
		t.Errorf("wrong verifier = %d", c)
	}
	c, b, _ = do("POST", "/api/oauth/approve", nil, approve, ck, "")
	u, _ = url.Parse(js(b)["redirect"].(string))
	code = u.Query().Get("code")
	c, tok := token(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID}, "redirect_uri": {"http://localhost:6789/callback"}, "code_verifier": {verifier}})
	access, _ := tok["access_token"].(string)
	refresh, _ := tok["refresh_token"].(string)
	if c != 200 || !strings.HasPrefix(access, "apo_") || !strings.HasPrefix(refresh, "apr_") {
		t.Fatalf("token = %d %v", c, tok)
	}
	if c, _ := token(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID}, "redirect_uri": {"http://localhost:6789/callback"}, "code_verifier": {verifier}}); c != 400 {
		t.Errorf("code reuse = %d", c)
	}

	// The access token works on MCP and on the API, but not on session-only routes.
	rpc := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "server_status", "arguments": map[string]any{}}}
	if c, b, _ := do("POST", "/mcp", nil, rpc, nil, access); c != 200 || !strings.Contains(string(b), "hostname") {
		t.Errorf("mcp with oauth token = %d %s", c, b)
	}
	if c, _, _ := do("GET", "/api/keys", nil, nil, nil, access); c != 403 {
		t.Errorf("keys via oauth = %d", c)
	}
	c, _, hdr = do("POST", "/mcp", nil, rpc, nil, "")
	if c != 401 || !strings.Contains(hdr.Get("WWW-Authenticate"), "resource_metadata") {
		t.Errorf("challenge = %d %q", c, hdr.Get("WWW-Authenticate"))
	}

	// Refresh rotates both tokens; the old refresh token dies.
	c, tok2 := token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {clientID}})
	access2, _ := tok2["access_token"].(string)
	if c != 200 || access2 == "" || access2 == access {
		t.Fatalf("refresh = %d %v", c, tok2)
	}
	if c, _ := token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {clientID}}); c != 400 {
		t.Errorf("old refresh token = %d", c)
	}
	if c, _, _ := do("POST", "/mcp", nil, rpc, nil, access); c != 401 {
		t.Errorf("old access token = %d", c)
	}

	// The person sees the connection and can disconnect it at any time.
	c, b, _ = do("GET", "/api/oauth/grants", nil, nil, ck, "")
	var gl struct {
		Grants []grantView `json:"grants"`
	}
	_ = json.Unmarshal(b, &gl)
	if c != 200 || len(gl.Grants) != 1 || gl.Grants[0].Client != "Claude" {
		t.Fatalf("grants = %d %s", c, b)
	}
	if c, _, _ := do("DELETE", "/api/oauth/grants/"+itoa(int(gl.Grants[0].ID)), nil, nil, ck, ""); c != 200 {
		t.Fatalf("disconnect = %d", c)
	}
	if c, _, _ := do("POST", "/mcp", nil, rpc, nil, access2); c != 401 {
		t.Errorf("token after disconnect = %d", c)
	}
	if c, _ := token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok2["refresh_token"].(string)}, "client_id": {clientID}}); c != 400 {
		t.Errorf("refresh after disconnect = %d", c)
	}
}
