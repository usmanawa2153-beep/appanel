package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// MCP (Model Context Protocol) lets an AI client such as Claude manage the
// panel. It speaks JSON-RPC over HTTP (the "streamable HTTP" transport, in its
// plain request/response form) at <panel>/<secret>/mcp and is authenticated
// with an API key. It is only served when the panel runs on a domain over
// HTTPS, so keys never travel over plain HTTP or to a bare IP address.
//
// Every tool call is forwarded to the panel's own API with the caller's own
// key, so roles, read-only keys and the session-only rules apply unchanged.

const mcpMaxReply = 60 << 10

var mcpVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpTool struct {
	Name        string
	Description string
	Schema      map[string]any
	// Build turns the tool's arguments into an API call.
	Build func(a map[string]any) (method, path string, body any, err string)
}

func obj(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

var (
	str      = map[string]any{"type": "string"}
	num      = map[string]any{"type": "number"}
	idRe     = regexp.MustCompile(`^[0-9]{1,18}$`)
	nameRe   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,120}$`)
	apiPathR = regexp.MustCompile(`^/api/[A-Za-z0-9/_.\-]*(\?[A-Za-z0-9_=&.%\-]*)?$`)
)

func argStr(a map[string]any, k string) string {
	if v, ok := a[k].(string); ok {
		return v
	}
	if f, ok := a[k].(float64); ok {
		return strings.TrimRight(strings.TrimRight(strings.TrimSpace(jsonNum(f)), "0"), ".")
	}
	return ""
}

func jsonNum(f float64) string { b, _ := json.Marshal(f); return string(b) }

func simpleGet(name, desc, path string) mcpTool {
	return mcpTool{Name: name, Description: desc, Schema: obj(map[string]any{}),
		Build: func(map[string]any) (string, string, any, string) { return "GET", path, nil, "" }}
}

func mcpTools() []mcpTool {
	idArg := func(a map[string]any) (string, string) {
		id := argStr(a, "id")
		if !idRe.MatchString(id) {
			return "", "id must be a number"
		}
		return id, ""
	}
	return append(baseTools(idArg), extraTools()...)
}

func baseTools(idArg func(map[string]any) (string, string)) []mcpTool {
	return []mcpTool{
		simpleGet("server_status", "CPU, memory, disk, network, load, uptime and OS of this server.", "/api/system"),
		simpleGet("list_sites", "Websites hosted on this server, with SSL status.", "/api/sites"),
		simpleGet("list_apps", "Apps deployed from GitHub, with their state and ports.", "/api/deploy"),
		{Name: "app_logs", Description: "Recent log lines of a deployed app.", Schema: obj(map[string]any{"id": num}, "id"),
			Build: func(a map[string]any) (string, string, any, string) {
				id, e := idArg(a)
				return "GET", "/api/deploy/" + id + "/logs", nil, e
			}},
		{Name: "app_action", Description: "Run an action on a deployed app: start, stop, restart or redeploy.",
			Schema: obj(map[string]any{"id": num, "action": map[string]any{"type": "string", "enum": []string{"start", "stop", "restart", "redeploy"}}}, "id", "action"),
			Build: func(a map[string]any) (string, string, any, string) {
				id, e := idArg(a)
				act := argStr(a, "action")
				if act != "start" && act != "stop" && act != "restart" && act != "redeploy" {
					e = "action must be start, stop, restart or redeploy"
				}
				return "POST", "/api/deploy/" + id + "/" + act, map[string]any{}, e
			}},
		simpleGet("list_databases", "MySQL and PostgreSQL databases on this server.", "/api/databases"),
		simpleGet("list_backups", "Backups of sites and databases.", "/api/backups"),
		simpleGet("firewall_status", "Firewall state and rules.", "/api/firewall"),
		simpleGet("list_jobs", "Recent background jobs (installs, deploys) with their state.", "/api/jobs"),
		{Name: "get_job", Description: "A background job with its steps and live log.", Schema: obj(map[string]any{"id": str}, "id"),
			Build: func(a map[string]any) (string, string, any, string) {
				id := argStr(a, "id")
				if !nameRe.MatchString(id) {
					return "", "", nil, "invalid job id"
				}
				return "GET", "/api/jobs/" + id, nil, ""
			}},
		simpleGet("check_update", "Whether a newer Appanel version is available.", "/api/update"),
		simpleGet("dns_zones", "DNS zones in the connected Cloudflare account.", "/api/dns/zones"),
		{Name: "dns_records", Description: "DNS records of one zone (give the domain name or the zone id).", Schema: obj(map[string]any{"zone": str}, "zone"),
			Build: func(a map[string]any) (string, string, any, string) {
				z := argStr(a, "zone")
				if !nameRe.MatchString(z) {
					return "", "", nil, "invalid zone"
				}
				return "GET", "/api/dns/zones/" + url.PathEscape(z) + "/records", nil, ""
			}},
		{Name: "api_request", Description: "Call any Appanel API endpoint, for everything the dedicated tools do not cover (create sites, issue SSL, back up, manage databases, deploy). Uses your key's own permissions. Paths start with /api/.",
			Schema: obj(map[string]any{
				"method": map[string]any{"type": "string", "enum": []string{"GET", "POST", "PUT", "DELETE"}},
				"path":   map[string]any{"type": "string", "description": "For example /api/sites or /api/backups/site"},
				"body":   map[string]any{"type": "object", "description": "JSON body for POST and PUT"},
			}, "method", "path"),
			Build: func(a map[string]any) (string, string, any, string) {
				m := strings.ToUpper(argStr(a, "method"))
				p := argStr(a, "path")
				if m != "GET" && m != "POST" && m != "PUT" && m != "DELETE" {
					return "", "", nil, "method must be GET, POST, PUT or DELETE"
				}
				if !apiPathR.MatchString(p) || strings.Contains(p, "..") || strings.HasPrefix(p, "/api/login") {
					return "", "", nil, "path must be a valid /api/ path"
				}
				return m, p, a["body"], ""
			}},
	}
}

// mcpGate says whether MCP may be served for this request.
func (s *Server) mcpGate(r *http.Request) (bool, string) {
	if s.publicHost(r) == "" {
		return false, "MCP is only available when the panel is opened on a domain over HTTPS."
	}
	if !isHTTPS(r) {
		return false, "MCP is only available over HTTPS."
	}
	return true, ""
}

// publicHost is the name people reach the panel by. It is the panel domain
// when one is attached. Otherwise it is read from an HTTPS request (Host,
// X-Forwarded-Host, or the browser's Origin/Referer, because a tunnel may
// rewrite Host to localhost) and remembered, so a panel published through a
// Cloudflare tunnel or any proxy works without extra setup. IPs and localhost
// never count.
func (s *Server) publicHost(r *http.Request) string {
	if s.cfg.PanelDomain != "" {
		return s.cfg.PanelDomain
	}
	if r != nil && isHTTPS(r) {
		cands := []string{r.Header.Get("X-Forwarded-Host"), r.Host}
		for _, k := range []string{"Origin", "Referer"} {
			if u, err := url.Parse(r.Header.Get(k)); err == nil && u.Scheme == "https" {
				cands = append(cands, u.Host)
			}
		}
		for _, c := range cands {
			if h := cleanPublicHost(c); h != "" {
				s.seenHost.Store(&h)
				return h
			}
		}
	}
	if p := s.seenHost.Load(); p != nil {
		return *p
	}
	return ""
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") ||
		strings.Contains(strings.ToLower(r.Header.Get("Cf-Visitor")), `"https"`)
}

var hostNameRe = regexp.MustCompile(`^[a-z0-9.-]+$`)

func cleanPublicHost(h string) string {
	h = strings.ToLower(hostOnly(strings.TrimSpace(strings.Split(h, ",")[0])))
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") || net.ParseIP(strings.Trim(h, "[]")) != nil ||
		!strings.Contains(h, ".") || !hostNameRe.MatchString(h) {
		return ""
	}
	return h
}

func (s *Server) mcpURL(r *http.Request) string {
	return "https://" + s.publicHost(r) + s.cfg.SecretPath + "/mcp"
}

// handleMCPInfo feeds the configuration help in the UI.
func (s *Server) handleMCPInfo(w http.ResponseWriter, r *http.Request) {
	tools := []map[string]string{}
	for _, t := range mcpTools() {
		tools = append(tools, map[string]string{"name": t.Name, "description": t.Description})
	}
	ready := s.publicHost(r) != ""
	reason := ""
	if !ready {
		reason = "MCP is only available when the panel runs on a domain over HTTPS. Open the panel on your domain (or attach one in Settings)."
	}
	out := map[string]any{"available": ready, "reason": reason, "tools": tools}
	if ready {
		out["url"] = s.mcpURL(r)
	}
	writeJSON(w, http.StatusOK, out)
}

func rpcErr(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": rawID(id), "error": map[string]any{"code": code, "message": msg}})
}

func rawID(id json.RawMessage) any {
	if len(id) == 0 {
		return nil
	}
	return id
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	if ok, why := s.mcpGate(r); !ok {
		writeErr(w, http.StatusForbidden, why)
		return
	}
	// Point OAuth clients at the discovery document (RFC 9728).
	w.Header().Set("WWW-Authenticate", `Bearer realm="appanel", resource_metadata="https://`+s.publicHost(r)+`/.well-known/oauth-protected-resource`+s.cfg.SecretPath+`/mcp"`)
	tok := bearerFrom(r)
	if tok == "" {
		writeErr(w, http.StatusUnauthorized, "sign in with OAuth, or send an API key as 'Authorization: Bearer apk_…'")
		return
	}
	u, ok := s.keyAuth(w, r, tok)
	if !ok {
		return
	}
	var req rpcReq
	if !decode(w, r, 1<<20, &req) {
		return
	}
	if len(req.ID) == 0 { // notification: nothing to answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ver := mcpVersions[0]
		for _, v := range mcpVersions {
			if v == p.ProtocolVersion {
				ver = v
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": rawID(req.ID), "result": map[string]any{
			"protocolVersion": ver,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "appanel", "version": s.version},
			"instructions":    "Appanel manages websites, apps, databases, DNS, backups and the firewall of one server. Your key's role decides what you may change.",
		}})
	case "ping":
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": rawID(req.ID), "result": map[string]any{}})
	case "tools/list":
		list := []map[string]any{}
		for _, t := range mcpTools() {
			list = append(list, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.Schema})
		}
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": rawID(req.ID), "result": map[string]any{"tools": list}})
	case "tools/call":
		var p struct {
			Name string         `json:"name"`
			Args map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			rpcErr(w, req.ID, -32602, "invalid params")
			return
		}
		var tool *mcpTool
		for _, t := range mcpTools() {
			if t.Name == p.Name {
				t := t
				tool = &t
			}
		}
		if tool == nil {
			rpcErr(w, req.ID, -32602, "unknown tool "+p.Name)
			return
		}
		if p.Args == nil {
			p.Args = map[string]any{}
		}
		method, path, body, bad := tool.Build(p.Args)
		text, isErr := bad, bad != ""
		if !isErr {
			text, isErr = s.mcpForward(r, method, path, body)
			logf("mcp %s by %s: %s %s", p.Name, u.Username, method, path)
		}
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": rawID(req.ID), "result": map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}}, "isError": isErr}})
	default:
		rpcErr(w, req.ID, -32601, "method not found: "+req.Method)
	}
}

// mcpForward runs an API call in-process with the caller's own credentials.
func (s *Server) mcpForward(orig *http.Request, method, path string, body any) (string, bool) {
	var rd io.Reader = http.NoBody
	if body != nil && method != "GET" && method != "DELETE" {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(orig.Context(), method, path, rd)
	if err != nil {
		return err.Error(), true
	}
	req.Header.Set("Authorization", orig.Header.Get("Authorization"))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = orig.RemoteAddr
	rec := &memResponse{h: http.Header{}, code: http.StatusOK}
	s.mux.ServeHTTP(rec, req)
	out := rec.buf.String()
	if len(out) > mcpMaxReply {
		out = out[:mcpMaxReply] + "\n… (truncated)"
	}
	if rec.code >= 400 {
		return "HTTP " + http.StatusText(rec.code) + ": " + out, true
	}
	return out, false
}

type memResponse struct {
	h    http.Header
	code int
	buf  bytes.Buffer
}

func (m *memResponse) Header() http.Header         { return m.h }
func (m *memResponse) WriteHeader(c int)           { m.code = c }
func (m *memResponse) Write(b []byte) (int, error) { return m.buf.Write(b) }
