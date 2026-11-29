package server

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/usmanawa2153-beep/appanel/internal/deploy"
	"github.com/usmanawa2153-beep/appanel/internal/sites"
	"github.com/usmanawa2153-beep/appanel/internal/store"
)

type depSites struct{ st *store.Store }

func (d depSites) Create(_ context.Context, in sites.CreateInput) (store.Site, error) {
	return d.st.CreateSite(store.Site{Domain: in.Domain, Type: in.Type, ProxyURL: in.ProxyURL, Enabled: true})
}
func (d depSites) Delete(_ context.Context, id int64) error { return d.st.DeleteSite(id) }

func TestDeployAPI(t *testing.T) {
	rn := &opsRunner{}
	var srv *Server
	e := newEnvWith(t, func(s *Server) {
		srv = s
		dir := t.TempDir()
		m := deploy.NewManager(s.st, depSites{s.st})
		m.Run = rn
		m.AppsRoot, m.UnitDir = filepath.Join(dir, "apps"), filepath.Join(dir, "units")
		m.EnvDir, m.ScriptDir = filepath.Join(dir, "env"), filepath.Join(dir, "scripts")
		_ = os.MkdirAll(m.UnitDir, 0o755)
		m.LookPath = func(n string) (string, error) { return "/usr/bin/" + n, nil }
		m.PortFree = func(int) bool { return true }
		s.SetDeploy(m)
	})
	ck := e.login()
	api := func(method, p string, body any) *http.Response {
		return e.do(method, secret+"/api/deploy"+p, body, ck, true)
	}

	// auth and CSRF
	res := e.do("GET", secret+"/api/deploy", nil, nil, false)
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated = %d", res.StatusCode)
	}
	res = e.do("POST", secret+"/api/deploy", map[string]any{"name": "x"}, ck, false)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("no CSRF = %d", res.StatusCode)
	}

	// validation
	res = api("POST", "", map[string]any{"name": "Bad Name", "kind": "docker", "image": "nginx", "container_port": 80})
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad name = %d", res.StatusCode)
	}

	// create
	res = api("POST", "", map[string]any{"name": "web", "kind": "docker", "image": "nginx:alpine", "container_port": 80,
		"env": map[string]string{"SECRET_KEY": "hunter2"}})
	var created struct {
		App deploy.View `json:"app"`
	}
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d", res.StatusCode)
	}
	decodeBody(t, res, &created)
	id := created.App.ID
	if id == 0 || created.App.Port < 20000 {
		t.Fatalf("created: %+v", created.App)
	}
	res = api("POST", "", map[string]any{"name": "web", "kind": "docker", "image": "nginx", "container_port": 80})
	res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Errorf("duplicate = %d, want 409", res.StatusCode)
	}

	// list never exposes values
	res = api("GET", "", nil)
	raw := new(strings.Builder)
	buf := make([]byte, 4096)
	for {
		n, err := res.Body.Read(buf)
		raw.Write(buf[:n])
		if err != nil {
			break
		}
	}
	res.Body.Close()
	if strings.Contains(raw.String(), "hunter2") {
		t.Fatal("list leaks environment values")
	}
	if !strings.Contains(raw.String(), `"runtimes"`) || !strings.Contains(raw.String(), "SECRET_KEY") {
		t.Errorf("list should have runtimes and env names: %s", raw.String())
	}

	// env editor endpoint returns values
	var envRes struct{ Env map[string]string }
	decodeBody(t, api("GET", "/"+i64(id)+"/env", nil), &envRes)
	if envRes.Env["SECRET_KEY"] != "hunter2" {
		t.Errorf("env = %v", envRes.Env)
	}

	// update env
	res = api("PUT", "/"+i64(id), map[string]any{"env": map[string]string{"A": "1"}, "env_set": true})
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("update = %d", res.StatusCode)
	}
	res = api("PUT", "/"+i64(id), map[string]any{"env": map[string]string{"PORT": "1"}, "env_set": true})
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("reserved env = %d", res.StatusCode)
	}

	// actions
	for _, a := range []string{"stop", "start", "restart"} {
		res = api("POST", "/"+i64(id)+"/"+a, nil)
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s = %d", a, res.StatusCode)
		}
	}
	res = api("POST", "/"+i64(id)+"/explode", nil)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown action = %d", res.StatusCode)
	}
	res = api("POST", "/9999/start", nil)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("missing app = %d", res.StatusCode)
	}

	// busy lock on redeploy and create
	srv.appBusy.Lock()
	res = api("POST", "/"+i64(id)+"/redeploy", nil)
	res.Body.Close()
	res2 := api("POST", "", map[string]any{"name": "other", "kind": "docker", "image": "nginx", "container_port": 80})
	res2.Body.Close()
	res3 := e.do("POST", secret+"/api/deploy-runtimes/node", nil, ck, true)
	res3.Body.Close()
	srv.appBusy.Unlock()
	if res.StatusCode != 409 || res2.StatusCode != 409 || res3.StatusCode != 409 {
		t.Errorf("busy = %d %d %d, want 409s", res.StatusCode, res2.StatusCode, res3.StatusCode)
	}

	// logs
	res = api("GET", "/"+i64(id)+"/logs?lines=50", nil)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("logs = %d", res.StatusCode)
	}

	// domain
	res = api("POST", "/"+i64(id)+"/domain", map[string]any{"domain": "app.example.com"})
	var withDomain deploy.View
	decodeBody(t, res, &withDomain)
	if withDomain.Domain != "app.example.com" {
		t.Errorf("domain = %q", withDomain.Domain)
	}
	res = api("DELETE", "/"+i64(id)+"/domain", nil)
	var without deploy.View
	decodeBody(t, res, &without)
	if without.Domain != "" || len(srv.st.ListSites()) != 0 {
		t.Errorf("domain should be removed: %+v", without)
	}

	// runtime install: unknown names are refused
	res = e.do("POST", secret+"/api/deploy-runtimes/rm-rf", nil, ck, true)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown runtime = %d", res.StatusCode)
	}

	// delete
	res = api("DELETE", "/"+i64(id), nil)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || len(srv.st.ListDeployments()) != 0 {
		t.Errorf("delete = %d", res.StatusCode)
	}
}
