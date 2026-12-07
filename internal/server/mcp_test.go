package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/usmanawa2153-beep/appanel/internal/config"
)

func TestMCP(t *testing.T) {
	var srv *Server
	e := newEnvWith(t, func(s *Server) { srv = s })
	ck := e.login()
	mk := func(scope string) string {
		r := e.do("POST", secret+"/api/keys", map[string]any{"name": "mcp-" + scope, "scope": scope}, ck, true)
		var out struct {
			Key string `json:"key"`
		}
		decodeBody(t, r, &out)
		return out.Key
	}
	full, ro := mk("full"), mk("read")

	call := func(key string, https bool, body any) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", e.ts.URL+secret+"/mcp", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		if https {
			req.Header.Set("X-Forwarded-Proto", "https")
		}
		if srv.cfg.PanelDomain != "" {
			req.Host = srv.cfg.PanelDomain
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	init := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-03-26"}}

	// No domain yet: refused, even with a valid key.
	if c, _ := call(full, true, init); c != http.StatusForbidden {
		t.Fatalf("without a domain = %d", c)
	}
	srv.cfg.PanelDomain = "panel.example.com"
	// Plain HTTP on the domain: refused.
	if c, _ := call(full, false, init); c != http.StatusForbidden {
		t.Fatalf("over http = %d", c)
	}
	if c, _ := call("", true, init); c != http.StatusUnauthorized {
		t.Fatalf("no key = %d", c)
	}
	if c, _ := call("apk_nope", true, init); c != http.StatusUnauthorized {
		t.Fatalf("bad key = %d", c)
	}
	c, out := call(full, true, init)
	res, _ := out["result"].(map[string]any)
	if c != 200 || res["protocolVersion"] != "2025-03-26" {
		t.Fatalf("initialize = %d %v", c, out)
	}
	list := func(key string) []any {
		_, o := call(key, true, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
		r, _ := o["result"].(map[string]any)
		l, _ := r["tools"].([]any)
		return l
	}
	if len(list(full)) < 10 {
		t.Fatalf("tools = %d", len(list(full)))
	}
	tool := func(key, name string, args map[string]any) (string, bool) {
		t.Helper()
		_, o := call(key, true, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
		r, _ := o["result"].(map[string]any)
		if r == nil {
			t.Fatalf("no result: %v", o)
		}
		content := r["content"].([]any)[0].(map[string]any)["text"].(string)
		return content, r["isError"] == true
	}
	if txt, isErr := tool(full, "server_status", nil); isErr || !strings.Contains(txt, "hostname") {
		t.Errorf("server_status = %v %q", isErr, txt)
	}
	if _, isErr := tool(full, "api_request", map[string]any{"method": "GET", "path": "/api/sites"}); isErr {
		t.Error("api_request GET /api/sites failed")
	}
	// Dangerous or malformed paths never reach the API.
	for _, p := range []string{"/api/login", "/etc/passwd", "/api/../x", "https://evil.example/api/x"} {
		if _, isErr := tool(full, "api_request", map[string]any{"method": "GET", "path": p}); !isErr {
			t.Errorf("path %q was allowed", p)
		}
	}
	// Session-only routes stay closed to keys, MCP included.
	if _, isErr := tool(full, "api_request", map[string]any{"method": "GET", "path": "/api/keys"}); !isErr {
		t.Error("keys listing reachable through MCP")
	}
	// A read-only key cannot change anything.
	if txt, isErr := tool(ro, "api_request", map[string]any{"method": "POST", "path": "/api/sites", "body": map[string]any{"domain": "a.example.com"}}); !isErr || !strings.Contains(txt, "read-only") {
		t.Errorf("read-only key wrote: %v %q", isErr, txt)
	}
	if _, o := call(full, true, map[string]any{"jsonrpc": "2.0", "id": 9, "method": "nope"}); o["error"] == nil {
		t.Error("unknown method should be a JSON-RPC error")
	}
	// Notifications get no body.
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	req, _ := http.NewRequest("POST", e.ts.URL+secret+"/mcp", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+full)
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Host = srv.cfg.PanelDomain
	r2, _ := http.DefaultClient.Do(req)
	r2.Body.Close()
	if r2.StatusCode != http.StatusAccepted {
		t.Errorf("notification = %d", r2.StatusCode)
	}
}

func TestClientIPBehindProxy(t *testing.T) {
	s := &Server{cfg: &config.Config{PanelDomain: "p.example.com"}}
	r, _ := http.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("CF-Connecting-IP", "203.0.113.9")
	r.Header.Set("X-Real-IP", "198.51.100.1")
	if got := s.clientIP(r); got != "203.0.113.9" {
		t.Errorf("tunnel ip = %q", got)
	}
	r.Header.Del("CF-Connecting-IP")
	if got := s.clientIP(r); got != "198.51.100.1" {
		t.Errorf("nginx ip = %q", got)
	}
	r.RemoteAddr = "192.0.2.7:1" // not local: headers are not trusted
	if got := s.clientIP(r); got != "192.0.2.7" {
		t.Errorf("remote ip = %q", got)
	}
}

func TestMCPPublicHostWithoutPanelDomain(t *testing.T) {
	s := &Server{cfg: &config.Config{SecretPath: "/abc"}}
	mk := func(host, proto string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = host
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
		return r
	}
	if got := s.publicHost(mk("appanel.us.ci", "https")); got != "appanel.us.ci" {
		t.Fatalf("tunnel host: %q", got)
	}
	s2 := &Server{cfg: &config.Config{}}
	if ok, _ := s2.mcpGate(mk("appanel.us.ci", "")); ok {
		t.Fatal("plain http must not open the gate")
	}
	for _, c := range [][2]string{{"1.2.3.4:443", "https"}, {"localhost:29585", "https"}, {"x", "https"}} {
		if got := s2.publicHost(mk(c[0], c[1])); got != "" {
			t.Fatalf("%v should not count, got %q", c, got)
		}
	}
	// A tunnel that rewrites Host to localhost: the browser's Origin names the domain.
	o := mk("localhost:29585", "https")
	o.Header.Set("Origin", "https://appanel.us.ci")
	if got := s.publicHost(o); got != "appanel.us.ci" {
		t.Fatalf("origin host: %q", got)
	}
	if got := s.publicHost(mk("localhost:29585", "https")); got != "appanel.us.ci" {
		t.Fatalf("remembered host: %q", got)
	}
	if ok, _ := s.mcpGate(mk("appanel.us.ci", "https")); !ok {
		t.Fatal("gate should open")
	}
}

func TestMCPExtraToolsBuild(t *testing.T) {
	seen := map[string]bool{}
	for _, tl := range mcpTools() {
		if seen[tl.Name] {
			t.Fatalf("duplicate tool %s", tl.Name)
		}
		seen[tl.Name] = true
	}
	for _, n := range []string{"create_site", "issue_ssl", "run_sql", "deploy_preset", "firewall_add_rule", "dns_point", "read_file"} {
		if !seen[n] {
			t.Fatalf("missing %s", n)
		}
	}
	for _, tl := range mcpTools() {
		if tl.Name == "backup_site" {
			m, p, b, e := tl.Build(map[string]any{"site_id": float64(7)})
			if e != "" || m != "POST" || p != "/api/backups/site" || b.(map[string]any)["site_id"] != int64(7) {
				t.Fatalf("backup_site: %v %v %v %v", m, p, b, e)
			}
			if _, _, _, e := tl.Build(map[string]any{"site_id": "x"}); e == "" {
				t.Fatal("bad id accepted")
			}
		}
	}
}

func TestArgStrKeepsTrailingZeros(t *testing.T) {
	for in, want := range map[float64]string{10: "10", 100: "100", 7: "7", 20: "20"} {
		if got := argStr(map[string]any{"id": in}, "id"); got != want {
			t.Fatalf("%v became %q, want %q", in, got, want)
		}
	}
}
