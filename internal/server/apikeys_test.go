package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAPIKeys(t *testing.T) {
	e := newEnvWith(t, func(s *Server) {})
	ck := e.login()

	res := e.do("POST", secret+"/api/keys", map[string]any{"name": "ci", "scope": "full"}, nil, true)
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous create = %d", res.StatusCode)
	}
	mk := func(name, scope string) string {
		r := e.do("POST", secret+"/api/keys", map[string]any{"name": name, "scope": scope}, ck, true)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create %s = %d", name, r.StatusCode)
		}
		var out struct {
			Key string `json:"key"`
		}
		decodeBody(t, r, &out)
		if !strings.HasPrefix(out.Key, "apk_") || len(out.Key) < 40 {
			t.Fatalf("key %q", out.Key)
		}
		return out.Key
	}
	for _, bad := range []map[string]any{{"name": "", "scope": "full"}, {"name": "x", "scope": "root"}} {
		r := e.do("POST", secret+"/api/keys", bad, ck, true)
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("bad key request %v = %d", bad, r.StatusCode)
		}
	}
	full, ro := mk("ci", "full"), mk("dash", "read")

	call := func(method, path, key string, body any) int {
		t.Helper()
		r := e.doBearer(method, secret+path, key, body)
		r.Body.Close()
		return r.StatusCode
	}
	if c := call("GET", "/api/me", full, nil); c != http.StatusOK {
		t.Errorf("full GET = %d", c)
	}
	if c := call("GET", "/api/me", "apk_"+strings.Repeat("0", 48), nil); c != http.StatusUnauthorized {
		t.Errorf("unknown key = %d", c)
	}
	if c := call("GET", "/api/me", "notakey", nil); c != http.StatusUnauthorized {
		t.Errorf("garbage key = %d", c)
	}
	// Writes need no CSRF header with a key, and are blocked for read-only keys.
	if c := call("POST", "/api/cron", ro, map[string]any{}); c != http.StatusForbidden {
		t.Errorf("read-only POST = %d", c)
	}
	if c := call("GET", "/api/cron", ro, nil); c != http.StatusOK {
		t.Errorf("read-only GET = %d", c)
	}
	if c := call("POST", "/api/cron", full, map[string]any{}); c == http.StatusForbidden || c == http.StatusUnauthorized {
		t.Errorf("full POST was refused as %d", c)
	}
	// Never available to a key.
	for _, p := range []struct{ m, path string }{
		{"GET", "/api/keys"}, {"POST", "/api/keys"}, {"POST", "/api/password"}, {"POST", "/api/2fa/disable"},
		{"PUT", "/api/settings"}, {"PUT", "/api/alerts"}, {"POST", "/api/update/apply"}, {"POST", "/api/logout"},
	} {
		if c := call(p.m, p.path, full, map[string]any{}); c != http.StatusForbidden {
			t.Errorf("%s %s with a key = %d, want 403", p.m, p.path, c)
		}
	}
	// The list never shows the key itself.
	r := e.do("GET", secret+"/api/keys", nil, ck, false)
	var l struct {
		Keys []struct {
			ID       int64  `json:"id"`
			Name     string `json:"name"`
			Prefix   string `json:"prefix"`
			LastUsed string `json:"last_used"`
		} `json:"keys"`
	}
	decodeBody(t, r, &l)
	if len(l.Keys) != 2 || l.Keys[0].Prefix != full[:8] || l.Keys[0].LastUsed == "" {
		t.Fatalf("list: %+v", l)
	}
	// Revoke.
	r = e.do("DELETE", secret+"/api/keys/"+itoa(int(l.Keys[0].ID)), nil, ck, true)
	r.Body.Close()
	if c := call("GET", "/api/me", full, nil); c != http.StatusUnauthorized {
		t.Errorf("revoked key = %d", c)
	}
	r = e.do("DELETE", secret+"/api/keys/9999", nil, ck, true)
	r.Body.Close()
	if r.StatusCode != http.StatusNotFound {
		t.Errorf("revoke unknown = %d", r.StatusCode)
	}
}

func (e *env) doBearer(method, path, key string, body any) *http.Response {
	e.t.Helper()
	var rd *bytes.Reader
	b, _ := json.Marshal(body)
	rd = bytes.NewReader(b)
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := e.cli.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}
