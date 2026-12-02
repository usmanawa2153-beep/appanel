package server

import (
	"net/http"
	"testing"
)

func TestRoleAllows(t *testing.T) {
	cases := []struct {
		role, pattern string
		want          bool
	}{
		{"", "DELETE /api/files", true},
		{"admin", "GET /api/terminal", true},
		{"editor", "POST /api/sites", true},
		{"editor", "POST /api/deploy", true},
		{"editor", "GET /api/firewall", true},
		{"editor", "POST /api/firewall/rules", false},
		{"editor", "GET /api/terminal", false},
		{"editor", "PUT /api/files/content", false},
		{"editor", "POST /api/cron", false},
		{"editor", "GET /api/users", false},
		{"editor", "PUT /api/settings", false},
		{"editor", "POST /api/password", true},
		{"viewer", "GET /api/sites", true},
		{"viewer", "POST /api/sites", false},
		{"viewer", "GET /api/files", false},
		{"viewer", "GET /api/deploy", false},
		{"viewer", "POST /api/password", true},
		{"nonsense", "GET /api/sites", false},
	}
	for _, c := range cases {
		if got := roleAllows(c.role, c.pattern); got != c.want {
			t.Errorf("roleAllows(%q, %q) = %v, want %v", c.role, c.pattern, got, c.want)
		}
	}
}

func TestUsersAPIAndRoles(t *testing.T) {
	e := newEnvWith(t, nil)
	ck := e.login()
	mk := func(name, role string) {
		t.Helper()
		r := e.do("POST", secret+"/api/users", map[string]string{"username": name, "password": "longenough-pass1", "role": role}, ck, true)
		r.Body.Close()
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create %s = %d", name, r.StatusCode)
		}
	}
	mk("eddie", "editor")
	mk("vera", "viewer")
	r := e.do("POST", secret+"/api/users", map[string]string{"username": "eddie", "password": "longenough-pass1", "role": "viewer"}, ck, true)
	r.Body.Close()
	if r.StatusCode != http.StatusConflict {
		t.Errorf("duplicate = %d", r.StatusCode)
	}
	for _, bad := range []map[string]string{
		{"username": "x", "password": "longenough-pass1", "role": "viewer"},
		{"username": "okname", "password": "short", "role": "viewer"},
		{"username": "okname", "password": "longenough-pass1", "role": "root"},
	} {
		r := e.do("POST", secret+"/api/users", bad, ck, true)
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("%v = %d", bad, r.StatusCode)
		}
	}
	signIn := func(name string) *http.Cookie {
		res := e.do("POST", secret+"/api/login", map[string]string{"username": name, "password": "longenough-pass1"}, nil, false)
		defer res.Body.Close()
		for _, c := range res.Cookies() {
			if c.Name == cookieName {
				return c
			}
		}
		t.Fatalf("login %s = %d", name, res.StatusCode)
		return nil
	}
	status := func(method, path string, body any, c *http.Cookie) int {
		r := e.do(method, secret+path, body, c, true)
		r.Body.Close()
		return r.StatusCode
	}
	editor, viewer := signIn("eddie"), signIn("vera")
	if c := status("GET", "/api/sites", nil, editor); c != 200 {
		t.Errorf("editor sites = %d", c)
	}
	if c := status("GET", "/api/users", nil, editor); c != http.StatusForbidden {
		t.Errorf("editor users = %d", c)
	}
	if c := status("GET", "/api/files?path=/", nil, editor); c != http.StatusForbidden {
		t.Errorf("editor files = %d", c)
	}
	if c := status("GET", "/api/sites", nil, viewer); c != 200 {
		t.Errorf("viewer sites = %d", c)
	}
	if c := status("POST", "/api/sites", map[string]string{"domain": "a.example.com"}, viewer); c != http.StatusForbidden {
		t.Errorf("viewer create = %d", c)
	}
	if c := status("GET", "/api/me", nil, viewer); c != 200 {
		t.Errorf("viewer me = %d", c)
	}

	// Promote the viewer: takes effect on the very next request.
	var list struct {
		Users []userView `json:"users"`
	}
	decodeBody(t, e.do("GET", secret+"/api/users", nil, ck, false), &list)
	var adminID, veraID int64
	for _, u := range list.Users {
		switch u.Username {
		case "admin":
			adminID = u.ID
			if !u.Self {
				t.Error("admin should be marked self")
			}
		case "vera":
			veraID = u.ID
		}
	}
	if c := status("PUT", "/api/users/"+itoa(int(veraID)), map[string]string{"role": "editor"}, ck); c != 200 {
		t.Fatalf("promote = %d", c)
	}
	if c := status("GET", "/api/files?path=/", nil, viewer); c != http.StatusForbidden {
		t.Errorf("editor still can't read files, got %d", c)
	}
	// Guards: last admin and self-delete.
	if c := status("PUT", "/api/users/"+itoa(int(adminID)), map[string]string{"role": "viewer"}, ck); c != http.StatusConflict {
		t.Errorf("demote last admin = %d", c)
	}
	if c := status("DELETE", "/api/users/"+itoa(int(adminID)), nil, ck); c != http.StatusConflict {
		t.Errorf("delete self = %d", c)
	}
	// Password reset signs the user out; deleting removes the account.
	if c := status("PUT", "/api/users/"+itoa(int(veraID)), map[string]string{"password": "brand-new-pass-22"}, ck); c != 200 {
		t.Fatalf("reset = %d", c)
	}
	if c := status("GET", "/api/sites", nil, viewer); c != http.StatusUnauthorized {
		t.Errorf("old session after reset = %d", c)
	}
	if c := status("DELETE", "/api/users/"+itoa(int(veraID)), nil, ck); c != 200 {
		t.Errorf("delete = %d", c)
	}
	res := e.do("POST", secret+"/api/login", map[string]string{"username": "vera", "password": "brand-new-pass-22"}, nil, false)
	res.Body.Close()
	if res.StatusCode == 200 {
		t.Error("deleted user can still sign in")
	}
}
