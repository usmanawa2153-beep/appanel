package server

import (
	"net/url"
	"strings"
)

// Helpers shared by the extra MCP tools. Every tool still goes through
// mcpForward, so roles, read-only keys and validation apply as in the UI.

type bld = func(a map[string]any) (string, string, any, string)

func enumArg(vals ...string) map[string]any {
	return map[string]any{"type": "string", "enum": vals}
}

func needID(a map[string]any, k string) (string, string) {
	v := argStr(a, k)
	if !idRe.MatchString(v) {
		return "", k + " must be a number"
	}
	return v, ""
}

func needName(a map[string]any, k string) (string, string) {
	v := argStr(a, k)
	if !nameRe.MatchString(v) {
		return "", "invalid " + k
	}
	return v, ""
}

func needEngine(a map[string]any) (string, string) {
	e := argStr(a, "engine")
	if e != "mysql" && e != "postgres" {
		return "", "engine must be mysql or postgres"
	}
	return e, ""
}

func pick(a map[string]any, keys ...string) map[string]any {
	m := map[string]any{}
	for _, k := range keys {
		if v, ok := a[k]; ok {
			m[k] = v
		}
	}
	return m
}

// extraTools are the dedicated tools beyond the read-only basics.
func extraTools() []mcpTool {
	return []mcpTool{
		{Name: "site_info", Description: "One website with its SSL, type and settings.", Schema: obj(map[string]any{"id": num}, "id"),
			Build: func(a map[string]any) (string, string, any, string) {
				id, e := needID(a, "id")
				return "GET", "/api/sites/" + id, nil, e
			}},
		{Name: "create_site", Description: "Create a website. type is static, php or proxy; proxy needs proxy_url, php may take php_socket. root is optional.",
			Schema: obj(map[string]any{"domain": str, "type": enumArg("static", "php", "proxy"), "aliases": map[string]any{"type": "array", "items": str},
				"root": str, "proxy_url": str, "php_socket": str}, "domain", "type"),
			Build: func(a map[string]any) (string, string, any, string) {
				if argStr(a, "domain") == "" {
					return "", "", nil, "domain is required"
				}
				return "POST", "/api/sites", pick(a, "domain", "type", "aliases", "root", "proxy_url", "php_socket"), ""
			}},
		{Name: "delete_site", Description: "Delete a website (its Nginx config; files are kept).", Schema: obj(map[string]any{"id": num}, "id"),
			Build: func(a map[string]any) (string, string, any, string) {
				id, e := needID(a, "id")
				return "DELETE", "/api/sites/" + id, nil, e
			}},
		{Name: "issue_ssl", Description: "Get a free Let's Encrypt certificate for a website. Runs in the background and returns a job id; follow it with get_job.",
			Schema: obj(map[string]any{"id": num}, "id"),
			Build: func(a map[string]any) (string, string, any, string) {
				id, e := needID(a, "id")
				return "POST", "/api/sites/" + id + "/ssl?async=1", map[string]any{}, e
			}},
		{Name: "backup_site", Description: "Back up a website's files.", Schema: obj(map[string]any{"site_id": num}, "site_id"),
			Build: func(a map[string]any) (string, string, any, string) {
				id, e := needID(a, "site_id")
				return "POST", "/api/backups/site", map[string]any{"site_id": jsonInt(id)}, e
			}},
		{Name: "backup_database", Description: "Back up one database.", Schema: obj(map[string]any{"engine": enumArg("mysql", "postgres"), "name": str}, "engine", "name"),
			Build: func(a map[string]any) (string, string, any, string) {
				en, e := needEngine(a)
				if e != "" {
					return "", "", nil, e
				}
				n, e := needName(a, "name")
				return "POST", "/api/backups/db", map[string]any{"engine": en, "name": n}, e
			}},
		{Name: "restore_backup", Description: "Restore a backup by its name (from list_backups). Overwrites current data.", Schema: obj(map[string]any{"name": str}, "name"),
			Build: func(a map[string]any) (string, string, any, string) {
				n, e := needName(a, "name")
				return "POST", "/api/backups/" + url.PathEscape(n) + "/restore", map[string]any{}, e
			}},
		{Name: "delete_backup", Description: "Delete a backup by its name.", Schema: obj(map[string]any{"name": str}, "name"),
			Build: func(a map[string]any) (string, string, any, string) {
				n, e := needName(a, "name")
				return "DELETE", "/api/backups/" + url.PathEscape(n), nil, e
			}},
		{Name: "create_database", Description: "Create a database. Returns its generated user and password once.", Schema: obj(map[string]any{"engine": enumArg("mysql", "postgres"), "name": str}, "engine", "name"),
			Build: func(a map[string]any) (string, string, any, string) {
				en, e := needEngine(a)
				if e != "" {
					return "", "", nil, e
				}
				return "POST", "/api/databases/" + en, map[string]any{"name": argStr(a, "name")}, ""
			}},
		{Name: "drop_database", Description: "Permanently delete a database and its user.", Schema: obj(map[string]any{"engine": enumArg("mysql", "postgres"), "name": str}, "engine", "name"),
			Build: func(a map[string]any) (string, string, any, string) {
				en, e := needEngine(a)
				if e != "" {
					return "", "", nil, e
				}
				n, e := needName(a, "name")
				return "DELETE", "/api/databases/" + en + "/" + n, nil, e
			}},
		{Name: "db_tables", Description: "Tables of a database.", Schema: obj(map[string]any{"engine": enumArg("mysql", "postgres"), "name": str}, "engine", "name"),
			Build: func(a map[string]any) (string, string, any, string) {
				en, e := needEngine(a)
				if e != "" {
					return "", "", nil, e
				}
				n, e := needName(a, "name")
				return "GET", "/api/databases/" + en + "/" + n + "/tables", nil, e
			}},
		{Name: "db_rows", Description: "Rows of one table (first page).", Schema: obj(map[string]any{"engine": enumArg("mysql", "postgres"), "name": str, "table": str}, "engine", "name", "table"),
			Build: func(a map[string]any) (string, string, any, string) {
				en, e := needEngine(a)
				if e != "" {
					return "", "", nil, e
				}
				n, e := needName(a, "name")
				if e != "" {
					return "", "", nil, e
				}
				t, e := needName(a, "table")
				return "GET", "/api/databases/" + en + "/" + n + "/tables/" + url.PathEscape(t), nil, e
			}},
		{Name: "run_sql", Description: "Run one SQL statement on a database and return the result.", Schema: obj(map[string]any{"engine": enumArg("mysql", "postgres"), "name": str, "sql": str}, "engine", "name", "sql"),
			Build: func(a map[string]any) (string, string, any, string) {
				en, e := needEngine(a)
				if e != "" {
					return "", "", nil, e
				}
				n, e := needName(a, "name")
				if e != "" {
					return "", "", nil, e
				}
				if strings.TrimSpace(argStr(a, "sql")) == "" {
					return "", "", nil, "sql is required"
				}
				return "POST", "/api/databases/" + en + "/" + n + "/query", map[string]any{"sql": argStr(a, "sql")}, ""
			}},
		simpleGet("list_app_presets", "Ready-made one-click apps (WordPress, Nexishare and more) and the values each needs.", "/api/deploy-presets"),
		{Name: "deploy_preset", Description: "Install a one-click app by preset id (see list_app_presets). values holds the secrets it asks for. Runs in the background and returns a job id.",
			Schema: obj(map[string]any{"preset": str, "name": str, "domain": str, "values": map[string]any{"type": "object"}}, "preset"),
			Build: func(a map[string]any) (string, string, any, string) {
				p, e := needName(a, "preset")
				return "POST", "/api/deploy-presets/" + p + "?async=1", pick(a, "name", "domain", "values"), e
			}},
		{Name: "deploy_app", Description: "Deploy an app from a GitHub repo. kind is node, python, go, static or docker; repo is an https GitHub URL. Runtime and env are set up for you; env holds secrets. Runs in the background and returns a job id.",
			Schema: obj(map[string]any{"name": str, "kind": str, "repo": str, "branch": str, "install_cmd": str, "start_cmd": str, "port": num,
				"image": str, "container_port": num, "env": map[string]any{"type": "object"}}, "name", "kind"),
			Build: func(a map[string]any) (string, string, any, string) {
				if argStr(a, "name") == "" || argStr(a, "kind") == "" {
					return "", "", nil, "name and kind are required"
				}
				return "POST", "/api/deploy?async=1", pick(a, "name", "kind", "repo", "branch", "install_cmd", "start_cmd", "port", "image", "container_port", "env"), ""
			}},
		{Name: "app_env", Description: "Environment variable names of an app (values are hidden).", Schema: obj(map[string]any{"id": num}, "id"),
			Build: func(a map[string]any) (string, string, any, string) {
				id, e := needID(a, "id")
				return "GET", "/api/deploy/" + id + "/env", nil, e
			}},
		{Name: "app_set_env", Description: "Set or remove environment variables of an app and restart it. values maps names to values; an empty value removes the variable. Other variables (and their secrets) are kept.",
			Schema: obj(map[string]any{"id": num, "values": map[string]any{"type": "object"}}, "id", "values"),
			Build: func(a map[string]any) (string, string, any, string) {
				id, e := needID(a, "id")
				v, ok := a["values"].(map[string]any)
				if e == "" && (!ok || len(v) == 0) {
					e = "values must list at least one variable"
				}
				return "PUT", "/api/deploy/" + id, map[string]any{"env_merge": v}, e
			}},
		{Name: "app_attach_domain", Description: "Serve an app on a domain through Nginx.", Schema: obj(map[string]any{"id": num, "domain": str}, "id", "domain"),
			Build: func(a map[string]any) (string, string, any, string) {
				id, e := needID(a, "id")
				return "POST", "/api/deploy/" + id + "/domain", map[string]any{"domain": argStr(a, "domain")}, e
			}},
		{Name: "delete_app", Description: "Remove a deployed app.", Schema: obj(map[string]any{"id": num}, "id"),
			Build: func(a map[string]any) (string, string, any, string) {
				id, e := needID(a, "id")
				return "DELETE", "/api/deploy/" + id, nil, e
			}},
		{Name: "firewall_add_rule", Description: "Add a firewall rule. action allow, deny, reject or limit; port like 443 or 8000:8100; proto tcp, udp or any; source optional IP or CIDR.",
			Schema: obj(map[string]any{"action": enumArg("allow", "deny", "reject", "limit"), "port": str, "proto": enumArg("tcp", "udp", "any"), "source": str}, "action", "port"),
			Build: func(a map[string]any) (string, string, any, string) {
				m := pick(a, "action", "port", "proto", "source")
				if argStr(a, "port") != "" {
					m["port"] = argStr(a, "port")
				}
				if argStr(a, "proto") == "" {
					m["proto"] = "tcp"
				}
				return "POST", "/api/firewall/rules", m, ""
			}},
		{Name: "firewall_delete_rule", Description: "Delete a firewall rule by its number and its exact \"to\" text, both from firewall_status (for example n 5, to \"8099/tcp\"). The text guards against deleting the wrong rule after the list changed.",
			Schema: obj(map[string]any{"n": num, "to": str}, "n", "to"),
			Build: func(a map[string]any) (string, string, any, string) {
				n, e := needID(a, "n")
				to := argStr(a, "to")
				if e == "" && to == "" {
					e = "to is required, copy it from firewall_status"
				}
				return "DELETE", "/api/firewall/rules/" + n + "?to=" + url.QueryEscape(to), nil, e
			}},
		simpleGet("list_cron", "Scheduled tasks (cron jobs) with their last run.", "/api/cron"),
		{Name: "create_cron", Description: "Create a scheduled task. schedule is a 5-field cron expression.", Schema: obj(map[string]any{"name": str, "schedule": str, "command": str, "enabled": map[string]any{"type": "boolean"}}, "name", "schedule", "command"),
			Build: func(a map[string]any) (string, string, any, string) {
				m := pick(a, "name", "schedule", "command")
				if v, ok := a["enabled"].(bool); ok {
					m["enabled"] = v
				} else {
					m["enabled"] = true
				}
				return "POST", "/api/cron", m, ""
			}},
		{Name: "run_cron", Description: "Run a scheduled task now.", Schema: obj(map[string]any{"id": str}, "id"),
			Build: func(a map[string]any) (string, string, any, string) {
				id, e := needName(a, "id")
				return "POST", "/api/cron/" + id + "/run", map[string]any{}, e
			}},
		{Name: "delete_cron", Description: "Delete a scheduled task.", Schema: obj(map[string]any{"id": str}, "id"),
			Build: func(a map[string]any) (string, string, any, string) {
				id, e := needName(a, "id")
				return "DELETE", "/api/cron/" + id, nil, e
			}},
		{Name: "dns_add_record", Description: "Add a DNS record to a zone.", Schema: obj(map[string]any{"zone": str, "type": str, "name": str, "content": str, "ttl": num, "proxied": map[string]any{"type": "boolean"}}, "zone", "type", "name", "content"),
			Build: func(a map[string]any) (string, string, any, string) {
				z, e := needName(a, "zone")
				return "POST", "/api/dns/zones/" + url.PathEscape(z) + "/records", pick(a, "type", "name", "content", "ttl", "proxied"), e
			}},
		{Name: "dns_delete_record", Description: "Delete a DNS record by id.", Schema: obj(map[string]any{"zone": str, "id": str}, "zone", "id"),
			Build: func(a map[string]any) (string, string, any, string) {
				z, e := needName(a, "zone")
				if e != "" {
					return "", "", nil, e
				}
				id, e := needName(a, "id")
				return "DELETE", "/api/dns/zones/" + url.PathEscape(z) + "/records/" + url.PathEscape(id), nil, e
			}},
		{Name: "dns_point", Description: "Point a name in a zone at an IP address (creates or updates the A record).", Schema: obj(map[string]any{"zone": str, "name": str, "ip": str, "proxied": map[string]any{"type": "boolean"}}, "zone", "name", "ip"),
			Build: func(a map[string]any) (string, string, any, string) {
				z, e := needName(a, "zone")
				return "POST", "/api/dns/zones/" + url.PathEscape(z) + "/point", pick(a, "name", "ip", "proxied"), e
			}},
		{Name: "read_file", Description: "Read a text file on the server.", Schema: obj(map[string]any{"path": str}, "path"),
			Build: func(a map[string]any) (string, string, any, string) {
				p := argStr(a, "path")
				if p == "" {
					return "", "", nil, "path is required"
				}
				return "GET", "/api/files/content?path=" + url.QueryEscape(p), nil, ""
			}},
		{Name: "list_files", Description: "List a folder on the server.", Schema: obj(map[string]any{"path": str}, "path"),
			Build: func(a map[string]any) (string, string, any, string) {
				return "GET", "/api/files?path=" + url.QueryEscape(argStr(a, "path")), nil, ""
			}},
		{Name: "write_file", Description: "Write a text file on the server (replaces its content).", Schema: obj(map[string]any{"path": str, "content": str}, "path", "content"),
			Build: func(a map[string]any) (string, string, any, string) {
				if argStr(a, "path") == "" {
					return "", "", nil, "path is required"
				}
				return "PUT", "/api/files/content", pick(a, "path", "content"), ""
			}},
		simpleGet("alert_settings", "Alert channels and thresholds.", "/api/alerts"),
		simpleGet("dns_status", "Which DNS provider is connected.", "/api/dns"),
		{Name: "update_panel", Description: "Install the newest Appanel version and restart the panel.", Schema: obj(map[string]any{}),
			Build: func(map[string]any) (string, string, any, string) {
				return "POST", "/api/update/apply", map[string]any{}, ""
			}},
	}
}

func jsonInt(s string) int64 {
	var n int64
	for _, c := range s {
		n = n*10 + int64(c-'0')
	}
	return n
}
