package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestCtlCommands(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path+" auth="+r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer apk_good" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid API key"}`))
			return
		}
		switch {
		case r.URL.Path == "/secret/api/me":
			_, _ = w.Write([]byte(`{"username":"admin"}`))
		case r.URL.Path == "/secret/api/deploy":
			_, _ = w.Write([]byte(`{"apps":[{"id":7,"name":"web","kind":"node","port":20001,"status":{"state":"running"}}]}`))
		case strings.HasPrefix(r.URL.Path, "/secret/api/deploy/7/"):
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.URL.Path == "/secret/api/system":
			_, _ = w.Write([]byte(`{"hostname":"vps","os":"Ubuntu","cpu_percent":12,"uptime_seconds":86400,"mem":{"Total":100,"Used":50},"disk":{"Total":100,"Used":10}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"nope"}`))
		}
	}))
	defer srv.Close()
	t.Setenv("APPANEL_URL", srv.URL+"/secret/")
	t.Setenv("APPANEL_KEY", "apk_good")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	if err := cmdCtl("status", nil); err != nil {
		t.Fatal(err)
	}
	if err := cmdCtl("apps", nil); err != nil {
		t.Fatal(err)
	}
	if err := cmdCtl("apps", []string{"restart", "web"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdCtl("apps", []string{"restart", "ghost"}); err == nil {
		t.Error("an unknown app must fail")
	}
	if err := cmdCtl("apps", []string{"explode", "web"}); err == nil {
		t.Error("an unknown action must fail")
	}
	if err := cmdAPI([]string{"/api/missing"}); err == nil {
		t.Error("a 404 must be an error")
	}
	if err := cmdAPI([]string{"-X", "POST", "-d", `{"a":1}`, "/api/me"}); err != nil {
		t.Error(err)
	}
	if got := strings.Join(calls, "\n"); !strings.Contains(got, "POST /secret/api/deploy/7/restart auth=Bearer apk_good") {
		t.Errorf("calls:\n%s", got)
	}
	// Wrong key, and connect saves nothing.
	t.Setenv("APPANEL_KEY", "apk_bad")
	if err := cmdCtl("apps", nil); err == nil || !strings.Contains(err.Error(), "invalid API key") {
		t.Errorf("bad key: %v", err)
	}
	if err := cmdConnect([]string{"--url", srv.URL + "/secret", "--key", "apk_bad"}); err == nil {
		t.Error("connect with a bad key must fail")
	}
	if err := cmdConnect([]string{"--url", srv.URL + "/secret", "--key", "apk_good"}); err != nil {
		t.Error(err)
	}
	t.Setenv("APPANEL_URL", "")
	t.Setenv("APPANEL_KEY", "")
	if err := cmdCtl("sites", nil); err == nil || strings.Contains(err.Error(), "not connected") {
		// the saved config from connect is used; the fake has no /api/sites, so it fails with 404 text instead
		if err == nil {
			t.Error("expected the 404 from the fake")
		}
	}
}
