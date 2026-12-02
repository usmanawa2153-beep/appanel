package server

import (
	"net/http"
	"strings"
)

// Roles. An empty role (accounts made before roles existed) counts as admin.
const (
	RoleAdmin  = "admin"
	RoleEditor = "editor"
	RoleViewer = "viewer"
)

func validRole(r string) bool { return r == RoleAdmin || r == RoleEditor || r == RoleViewer }

// Everyone may manage their own sign-in.
var ownAccount = map[string]bool{
	"POST /api/logout": true, "POST /api/password": true, "GET /api/me": true,
	"GET /api/oauth/authorize-info": true, "POST /api/oauth/approve": true, "GET /api/oauth/grants": true, "DELETE /api/oauth/grants/{id}": true,
	"POST /api/2fa/setup": true, "POST /api/2fa/enable": true, "POST /api/2fa/disable": true,
}

// A viewer may only read these.
var viewerReads = map[string]bool{
	"GET /api/system": true, "GET /api/sites": true, "GET /api/sites/status": true, "GET /api/sites/{id}": true,
	"GET /api/firewall": true, "GET /api/databases": true, "GET /api/backups": true,
	"GET /api/dns": true, "GET /api/dns/zones": true, "GET /api/dns/zones/{zone}/records": true,
	"GET /api/update": true, "GET /api/settings": true, "GET /api/jobs": true, "GET /api/jobs/{id}": true,
}

// An editor runs sites, apps, databases, DNS and backups, but not what is
// effectively root on the machine or the panel's own configuration.
var editorDenied = []string{
	"/api/users", "/api/keys", "/api/mcp", "/api/terminal", "/api/files", "/api/cron",
	"/api/alerts", "/api/ai", "/api/update/apply",
}

// roleAllows reports whether a user with this role may call the route that
// matched (pattern is "METHOD /path", as in http.Request.Pattern).
func roleAllows(role, pattern string) bool {
	if role == "" || role == RoleAdmin {
		return true
	}
	if ownAccount[pattern] {
		return true
	}
	method, path, _ := strings.Cut(pattern, " ")
	read := method == http.MethodGet || method == http.MethodHead
	switch role {
	case RoleViewer:
		return viewerReads[pattern]
	case RoleEditor:
		for _, p := range editorDenied {
			if path == p || strings.HasPrefix(path, p+"/") {
				return false
			}
		}
		if path == "/api/settings" && !read {
			return false
		}
		if strings.HasPrefix(path, "/api/firewall") && !read {
			return false
		}
		return true
	}
	return false
}
