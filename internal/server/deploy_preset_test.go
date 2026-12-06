package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/databases"
	"github.com/usmanawa2153-beep/appanel/internal/deploy"
)

type jobBody struct {
	State  string `json:"state"`
	Error  string `json:"error"`
	Log    string `json:"log"`
	Result struct {
		After   string `json:"after"`
		Warning string `json:"warning"`
	} `json:"result"`
}

func TestOneClickPreset(t *testing.T) {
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
		dbm := databases.NewManager()
		dbm.Runner = rn
		dbm.LookPath = func(string) (string, error) { return "/usr/bin/x", nil }
		s.SetDatabaseManager(dbm)
	})
	ck := e.login()

	res := e.do("GET", secret+"/api/deploy-presets", nil, ck, false)
	var pl struct {
		Presets []deploy.Preset `json:"presets"`
	}
	decodeBody(t, res, &pl)
	if len(pl.Presets) == 0 || pl.Presets[0].ID != "nexishare" {
		t.Fatalf("presets: %+v", pl)
	}
	res = e.do("POST", secret+"/api/deploy-presets/nope", map[string]any{}, ck, true)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown preset = %d", res.StatusCode)
	}

	res = e.do("POST", secret+"/api/deploy-presets/nexishare", map[string]any{
		"name": "nexi", "domain": "go.example.com",
		"values": map[string]string{"GEOIP_TOKEN": "tok123"}}, ck, true)
	var acc struct {
		Job string `json:"job"`
	}
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("preset = %d", res.StatusCode)
	}
	decodeBody(t, res, &acc)
	var jb jobBody
	for i := 0; i < 200; i++ {
		r := e.do("GET", secret+"/api/deploy-jobs/"+acc.Job, nil, ck, false)
		decodeBody(t, r, &jb)
		if jb.State != "running" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if jb.State != "done" {
		t.Fatalf("job: %+v", jb)
	}
	ds := srv.st.ListDeployments()
	if len(ds) != 1 {
		t.Fatalf("deployments: %d (job %+v)", len(ds), jb)
	}
	d := ds[0]
	for _, k := range []string{"AUTH_SECRET", "DB_NAME", "DB_USER", "DB_PASSWORD", "APP_URL", "UPLOAD_DIR", "TRUST_PROXY"} {
		if d.Env[k] == "" {
			t.Errorf("%s was not generated", k)
		}
	}
	if len(d.Env["AUTH_SECRET"]) < 64 || d.Env["APP_URL"] != "https://go.example.com" || d.Env["GEOIP_TOKEN"] != "tok123" {
		t.Errorf("env: %v", d.Env)
	}
	if d.SiteID == 0 {
		t.Error("domain should be attached")
	}
	if !strings.Contains(strings.Join(rn.calls, "\n"), "(npm ci || npm install) && npm run build") {
		t.Error("build command should run")
	}

	// The same name again is refused; a stray key is refused.
	res = e.do("POST", secret+"/api/deploy-presets/nexishare", map[string]any{"name": "nexi"}, ck, true)
	res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Errorf("duplicate = %d", res.StatusCode)
	}
	res = e.do("POST", secret+"/api/deploy-presets/nexishare", map[string]any{"name": "n2", "values": map[string]string{"DB_HOST": "evil"}}, ck, true)
	decodeBody(t, res, &acc)
	for i := 0; i < 200; i++ {
		r := e.do("GET", secret+"/api/deploy-jobs/"+acc.Job, nil, ck, false)
		decodeBody(t, r, &jb)
		if jb.State != "running" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if jb.State != "failed" || !strings.Contains(jb.Error, "not a setting") {
		t.Errorf("stray key: %+v", jb)
	}

	// Unknown job.
	r := e.do("GET", secret+"/api/deploy-jobs/zzz", nil, ck, false)
	r.Body.Close()
	if r.StatusCode != http.StatusNotFound {
		t.Errorf("unknown job = %d", r.StatusCode)
	}
}
