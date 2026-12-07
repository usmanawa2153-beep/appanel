package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/usmanawa2153-beep/appanel/internal/sites"
	"github.com/usmanawa2153-beep/appanel/internal/store"
)

type fakeRun struct {
	mu    sync.Mutex
	cmds  []string
	reply func(cmd string) (string, error)
}

func (f *fakeRun) Run(_ context.Context, name string, args ...string) (string, error) {
	cmd := strings.Join(append([]string{name}, args...), " ")
	f.mu.Lock()
	f.cmds = append(f.cmds, cmd)
	f.mu.Unlock()
	if f.reply != nil {
		return f.reply(cmd)
	}
	return "", nil
}
func (f *fakeRun) RunInput(ctx context.Context, _ string, name string, args ...string) (string, error) {
	return f.Run(ctx, name, args...)
}
func (f *fakeRun) ran(sub string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.cmds {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

type fakeSites struct {
	st      *store.Store
	deleted []int64
	fail    error
}

func (f *fakeSites) Create(_ context.Context, in sites.CreateInput) (store.Site, error) {
	if f.fail != nil {
		return store.Site{}, f.fail
	}
	return f.st.CreateSite(store.Site{Domain: in.Domain, Type: in.Type, ProxyURL: in.ProxyURL, Enabled: true})
}
func (f *fakeSites) Delete(_ context.Context, id int64) error {
	f.deleted = append(f.deleted, id)
	return f.st.DeleteSite(id)
}

type env struct {
	m  *Manager
	r  *fakeRun
	fs *fakeSites
	st *store.Store
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRun{}
	fs := &fakeSites{st: st}
	m := NewManager(st, fs)
	m.Run = r
	m.AppsRoot = filepath.Join(dir, "apps")
	m.UnitDir = filepath.Join(dir, "units")
	m.EnvDir = filepath.Join(dir, "env")
	m.ScriptDir = filepath.Join(dir, "scripts")
	for _, p := range []string{m.AppsRoot, m.UnitDir} {
		_ = os.MkdirAll(p, 0o755)
	}
	m.LookPath = func(s string) (string, error) { return "/usr/bin/" + s, nil }
	m.PortFree = func(int) bool { return true }
	return &env{m, r, fs, st}
}

func TestValidation(t *testing.T) {
	bad := []Input{
		{Name: "Bad Name", Kind: "node"},
		{Name: "-x", Kind: "node"},
		{Name: "ok", Kind: "ruby"},
		{Name: "ok", Kind: "node", Repo: "git@github.com:a/b.git"},
		{Name: "ok", Kind: "node", Repo: "https://x.com/a/b", Branch: "--upload-pack=evil"},
		{Name: "ok", Kind: "node", StartCmd: "a\x00b"},
		{Name: "ok", Kind: "python"}, // needs a start command
		{Name: "ok", Kind: "docker", Image: "-evil", ContainerPort: 80},
		{Name: "ok", Kind: "docker", Image: "nginx", ContainerPort: 0},
		{Name: "ok", Kind: "docker", Image: "nginx", ContainerPort: 80, DataPath: "relative"},
		{Name: "ok", Kind: "node", Port: 80},
		{Name: "ok", Kind: "node", Env: map[string]string{"PORT": "1"}},
		{Name: "ok", Kind: "node", Env: map[string]string{"A B": "1"}},
		{Name: "ok", Kind: "node", Env: map[string]string{"A": "x\ny"}},
	}
	for i, in := range bad {
		in := in
		if err := in.normalize(); err == nil {
			t.Errorf("case %d should be rejected: %+v", i, in)
		}
	}
	good := Input{Name: " My-App ", Kind: "node", Repo: "https://github.com/a/b.git", Branch: "main"}
	if err := good.normalize(); err != nil || good.Name != "my-app" || good.StartCmd != "npm start" {
		t.Fatalf("good input: %v %+v", err, good)
	}
}

func TestRenderEnvQuoting(t *testing.T) {
	d := store.Deployment{Kind: store.DeployNode, Port: 20001, Env: map[string]string{"B": `a"b\c $HOME`, "A": "1"}}
	out := RenderEnvFile(d)
	for _, want := range []string{"PORT=20001\n", "HOST=127.0.0.1\n", "NODE_ENV=production\n", "A=\"1\"\n", `B="a\"b\\c $HOME"` + "\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("env file missing %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "A=") > strings.Index(out, "B=") {
		t.Error("variables should be sorted")
	}
	py := RenderEnvFile(store.Deployment{Kind: store.DeployPython, Dir: "/var/www/apps/x", Port: 20002})
	if !strings.Contains(py, `PATH="/var/www/apps/x/.venv/bin:`) {
		t.Errorf("python PATH: %s", py)
	}
}

func TestRenderUnitAndScript(t *testing.T) {
	e := newEnv(t)
	d := store.Deployment{Name: "shop", Kind: store.DeployNode, Dir: "/var/www/apps/shop", StartCmd: "node server.js --flag 'x'"}
	u := e.m.RenderUnit(d)
	for _, want := range []string{"User=appanel-app", "WorkingDirectory=/var/www/apps/shop", "Restart=always", "NoNewPrivileges=true", "ExecStart=/bin/bash " + e.m.scriptPath(d)} {
		if !strings.Contains(u, want) {
			t.Errorf("unit missing %q", want)
		}
	}
	s := RenderScript(d)
	if !strings.Contains(s, "cd '/var/www/apps/shop'") || !strings.Contains(s, "exec node server.js --flag 'x'") {
		t.Errorf("script: %s", s)
	}
}

func TestCreateDocker(t *testing.T) {
	e := newEnv(t)
	d, _, err := e.m.Create(context.Background(), Input{Name: "web", Kind: "docker", Image: "nginx:alpine", ContainerPort: 80, DataPath: "/data", Env: map[string]string{"A": "b c"}})
	if err != nil {
		t.Fatal(err)
	}
	if d.Port < 20000 || d.ID == 0 {
		t.Fatalf("deployment: %+v", d)
	}
	if !e.r.ran("docker pull nginx:alpine") {
		t.Error("image should be pulled")
	}
	var run string
	for _, c := range e.r.cmds {
		if strings.HasPrefix(c, "docker run") {
			run = c
		}
	}
	for _, want := range []string{"--name appanel-web", "--restart unless-stopped", "-p 127.0.0.1:" + itoa(d.Port) + ":80", "-v appanel-web-data:/data", "nginx:alpine"} {
		if !strings.Contains(run, want) {
			t.Errorf("docker run missing %q: %s", want, run)
		}
	}
	b, err := os.ReadFile(e.m.envPath(d))
	if err != nil || string(b) != "A=b c\n" {
		t.Fatalf("docker env file: %q %v", b, err)
	}
	fi, _ := os.Stat(e.m.envPath(d))
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("env file mode %v", fi.Mode().Perm())
	}
	if _, _, err := e.m.Create(context.Background(), Input{Name: "web", Kind: "docker", Image: "nginx", ContainerPort: 80}); !errors.Is(err, ErrExists) {
		t.Errorf("duplicate name: %v", err)
	}
}

func itoa(n int) string { return fmtInt(n) }
func fmtInt(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

func TestCreateDockerPullFailureLeavesNothing(t *testing.T) {
	e := newEnv(t)
	e.r.reply = func(c string) (string, error) {
		if strings.HasPrefix(c, "docker pull") {
			return "pull access denied", errors.New("exit 1")
		}
		return "", nil
	}
	if _, log, err := e.m.Create(context.Background(), Input{Name: "x", Kind: "docker", Image: "nope/nope", ContainerPort: 80}); err == nil || !strings.Contains(err.Error(), "pull") {
		t.Fatalf("want pull error, got %v (%s)", err, log)
	}
	if len(e.st.ListDeployments()) != 0 {
		t.Error("nothing should be saved")
	}
}

func TestCreateNodeWithoutRepoDoesNotStart(t *testing.T) {
	e := newEnv(t)
	e.r.reply = func(c string) (string, error) {
		if strings.HasPrefix(c, "id -u") {
			return "", errors.New("no such user")
		}
		return "", nil
	}
	d, _, err := e.m.Create(context.Background(), Input{Name: "empty", Kind: "python", StartCmd: "python3 app.py"})
	if err != nil {
		t.Fatal(err)
	}
	if !e.r.ran("systemctl enable appanel-app-empty.service") || e.r.ran("--now appanel-app-empty") {
		t.Errorf("an app with no code yet must be enabled but not started: %v", e.r.cmds)
	}
	if !e.r.ran("useradd --system") {
		t.Error("the app user should be created")
	}
	if d.Dir == "" {
		t.Error("folder not set")
	}
}

func TestCreateNodeFromGit(t *testing.T) {
	e := newEnv(t)
	d, _, err := e.m.Create(context.Background(), Input{Name: "api", Kind: "node", Repo: "https://github.com/a/b.git", Branch: "main", Env: map[string]string{"TOKEN": "s3cret"}})
	if err != nil {
		t.Fatal(err)
	}
	if d.Dir != filepath.Join(e.m.AppsRoot, "api") || d.StartCmd != "npm start" {
		t.Fatalf("deployment: %+v", d)
	}
	for _, want := range []string{"chown -R appanel-app:appanel-app", "git -C " + d.Dir + " clone --depth 1 --branch main -- https://github.com/a/b.git .", "npm install --omit=dev", "systemctl daemon-reload", "systemctl enable --now appanel-app-api.service"} {
		if !e.r.ran(want) {
			t.Errorf("missing command %q in %v", want, e.r.cmds)
		}
	}
	for _, p := range []string{e.m.unitPath(d), e.m.envPath(d), e.m.scriptPath(d)} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("missing %s", p)
		}
	}
	env, _ := os.ReadFile(e.m.envPath(d))
	if !strings.Contains(string(env), `TOKEN="s3cret"`) {
		t.Error("env var missing")
	}
	// the secret must never reach a view
	v := e.m.View(context.Background(), d)
	if v.Deployment.Env != nil || len(v.EnvKeys) != 1 || v.EnvKeys[0] != "TOKEN" {
		t.Errorf("view leaks env: %+v", v)
	}
}

func TestCreateNodeFailureCleansUp(t *testing.T) {
	e := newEnv(t)
	e.r.reply = func(c string) (string, error) {
		if strings.Contains(c, "npm install") {
			return "ERESOLVE boom", errors.New("exit 1")
		}
		return "", nil
	}
	_, _, err := e.m.Create(context.Background(), Input{Name: "api", Kind: "node", Repo: "https://github.com/a/b.git"})
	if err == nil || !strings.Contains(err.Error(), "dependencies") {
		t.Fatalf("want dependency error, got %v", err)
	}
	if _, serr := os.Stat(filepath.Join(e.m.AppsRoot, "api")); serr == nil {
		t.Error("app folder should be removed after a failed create")
	}
	if len(e.st.ListDeployments()) != 0 {
		t.Error("nothing should be saved")
	}
}

func TestMissingRuntimeIsInstalled(t *testing.T) {
	e := newEnv(t)
	e.m.LookPath = func(s string) (string, error) {
		if s == "docker" {
			return "", os.ErrNotExist
		}
		return "/usr/bin/" + s, nil
	}
	if _, _, err := e.m.Create(context.Background(), Input{Name: "x", Kind: "docker", Image: "nginx", ContainerPort: 80}); err != nil {
		t.Fatal(err)
	}
	if !e.r.ran("install -y docker.io") {
		t.Errorf("docker should be installed first: %v", e.r.cmds)
	}
	rs := e.m.Runtimes(context.Background())
	for _, r := range rs {
		if r.Name == "docker" && r.Installed {
			t.Error("docker should show as missing in this fake")
		}
	}
}

func TestNodeInstalledAutomaticallyAndTooOld(t *testing.T) {
	e := newEnv(t)
	have := false
	e.m.LookPath = func(s string) (string, error) {
		if (s == "node" || s == "npm") && !have {
			return "", os.ErrNotExist
		}
		return "/usr/bin/" + s, nil
	}
	e.r.reply = func(cmd string) (string, error) {
		if strings.Contains(cmd, "install -y nodejs") {
			have = true
		}
		if strings.HasSuffix(cmd, "node --version") {
			return "v18.19.1\n", nil
		}
		return "", nil
	}
	if _, _, err := e.m.Create(context.Background(), Input{Name: "n1", Kind: "node", NodeMin: 20}); err != nil {
		t.Fatal(err)
	}
	if !e.r.ran("setup_22.x") {
		t.Errorf("NodeSource should be used: %v", e.r.cmds)
	}
	// Installed but too old: upgrade again.
	e.r.cmds = nil
	if _, _, err := e.m.Create(context.Background(), Input{Name: "n2", Kind: "node", NodeMin: 20}); err != nil {
		t.Fatal(err)
	}
	if !e.r.ran("setup_22.x") {
		t.Errorf("an old Node.js should be upgraded: %v", e.r.cmds)
	}
	// Old but no minimum asked: leave it alone.
	e.r.cmds = nil
	if _, _, err := e.m.Create(context.Background(), Input{Name: "n3", Kind: "node"}); err != nil {
		t.Fatal(err)
	}
	if e.r.ran("setup_22.x") {
		t.Error("should not reinstall without a minimum")
	}
}

func TestNodeFallsBackToDistroPackage(t *testing.T) {
	e := newEnv(t)
	e.r.reply = func(cmd string) (string, error) {
		if strings.Contains(cmd, "setup_22.x") {
			return "curl: (6) could not resolve host", errors.New("exit 6")
		}
		return "", nil
	}
	log, err := e.m.InstallRuntime(context.Background(), "node")
	if err != nil {
		t.Fatal(err)
	}
	if !e.r.ran("install -y nodejs npm") || !strings.Contains(log, "distribution package") {
		t.Errorf("got %v", e.r.cmds)
	}
}

func TestPortPicking(t *testing.T) {
	e := newEnv(t)
	p1, _ := e.m.pickPort(0)
	if p1 != 20000 {
		t.Fatalf("first port %d", p1)
	}
	_, _ = e.st.CreateDeployment(store.Deployment{Name: "a", Kind: "docker", Port: 20000})
	e.m.PortFree = func(p int) bool { return p != 20001 }
	p2, _ := e.m.pickPort(0)
	if p2 != 20002 {
		t.Fatalf("should skip used and busy ports, got %d", p2)
	}
	if _, err := e.m.pickPort(20000); err == nil {
		t.Error("explicit port already used should fail")
	}
	if _, err := e.m.pickPort(20001); err == nil {
		t.Error("explicit busy port should fail")
	}
}

func TestStatusParsing(t *testing.T) {
	e := newEnv(t)
	e.r.reply = func(c string) (string, error) {
		switch {
		case strings.HasPrefix(c, "systemctl show"):
			return "ActiveState=active\nSubState=running\nNRestarts=3\nActiveEnterTimestamp=Sun 2026-11-29 09:00:00 PKT\n", nil
		case strings.HasPrefix(c, "docker inspect"):
			return "exited 0 2026-11-29T04:00:00Z\n", nil
		}
		return "", nil
	}
	s := e.m.StatusOf(context.Background(), store.Deployment{Name: "a", Kind: "node"})
	if s.State != "running" || s.Restarts != 3 || s.Since == "" {
		t.Errorf("node status %+v", s)
	}
	s = e.m.StatusOf(context.Background(), store.Deployment{Name: "a", Kind: "docker"})
	if s.State != "stopped" || s.Detail != "exited" {
		t.Errorf("docker status %+v", s)
	}
	e.r.reply = func(string) (string, error) { return "ActiveState=failed\nSubState=failed\n", nil }
	if s := e.m.StatusOf(context.Background(), store.Deployment{Name: "a", Kind: "node"}); s.State != "failed" {
		t.Errorf("failed status %+v", s)
	}
}

func TestActionsAndLogs(t *testing.T) {
	e := newEnv(t)
	n, _ := e.st.CreateDeployment(store.Deployment{Name: "n", Kind: "node", Dir: filepath.Join(e.m.AppsRoot, "n"), Port: 20000})
	d, _ := e.st.CreateDeployment(store.Deployment{Name: "d", Kind: "docker", Image: "nginx", ContainerPort: 80, Port: 20001})
	for _, a := range []string{"start", "stop", "restart"} {
		if _, err := e.m.Action(context.Background(), n.ID, a); err != nil {
			t.Fatal(err)
		}
		if _, err := e.m.Action(context.Background(), d.ID, a); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"systemctl stop appanel-app-n.service", "docker restart appanel-d"} {
		if !e.r.ran(want) {
			t.Errorf("missing %q", want)
		}
	}
	if _, err := e.m.Action(context.Background(), n.ID, "explode"); err == nil {
		t.Error("unknown action should fail")
	}
	if _, err := e.m.Action(context.Background(), 999, "start"); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
	e.r.reply = func(string) (string, error) { return "line1\nline2\n", nil }
	out, err := e.m.Logs(context.Background(), n.ID, 99999)
	if err != nil || out != "line1\nline2\n" {
		t.Fatalf("logs: %q %v", out, err)
	}
	if !e.r.ran("journalctl -u appanel-app-n.service -n 200") {
		t.Errorf("logs should clamp to 200 lines: %v", e.r.cmds)
	}
	_, _ = e.m.Logs(context.Background(), d.ID, 50)
	if !e.r.ran("docker logs --tail 50") {
		t.Error("docker logs")
	}
}

func TestRedeploy(t *testing.T) {
	e := newEnv(t)
	n, _ := e.st.CreateDeployment(store.Deployment{Name: "n", Kind: "node", Dir: filepath.Join(e.m.AppsRoot, "n"), Repo: "https://github.com/a/b", Port: 20000})
	if _, err := e.m.Action(context.Background(), n.ID, "redeploy"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"pull --ff-only", "npm install --omit=dev", "systemctl restart appanel-app-n.service"} {
		if !e.r.ran(want) {
			t.Errorf("redeploy missing %q: %v", want, e.r.cmds)
		}
	}
}

func TestUpdateRewritesAndRestarts(t *testing.T) {
	e := newEnv(t)
	d, _, err := e.m.Create(context.Background(), Input{Name: "py", Kind: "python", StartCmd: "gunicorn app:app -b 127.0.0.1:$PORT"})
	if err != nil {
		t.Fatal(err)
	}
	cmd, empty := "gunicorn -w 2 app:app -b 127.0.0.1:$PORT", ""
	if _, err := e.m.Update(context.Background(), d.ID, Update{StartCmd: &empty}); err == nil {
		t.Error("empty start command should fail")
	}
	got, err := e.m.Update(context.Background(), d.ID, Update{StartCmd: &cmd, Env: map[string]string{"X": "1"}, EnvSet: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.StartCmd != cmd {
		t.Fatalf("start command not saved: %+v", got)
	}
	s, _ := os.ReadFile(e.m.scriptPath(d))
	if !strings.Contains(string(s), "gunicorn -w 2") {
		t.Errorf("script not rewritten: %s", s)
	}
	if !e.r.ran("systemctl restart appanel-app-py.service") {
		t.Error("app should restart after an update")
	}
	if _, err := e.m.Update(context.Background(), d.ID, Update{Env: map[string]string{"PORT": "1"}, EnvSet: true}); err == nil {
		t.Error("PORT is reserved")
	}
}

func TestAttachDetachDelete(t *testing.T) {
	e := newEnv(t)
	d, _, err := e.m.Create(context.Background(), Input{Name: "web", Kind: "docker", Image: "nginx", ContainerPort: 80})
	if err != nil {
		t.Fatal(err)
	}
	site, err := e.m.Attach(context.Background(), d.ID, "app.example.com")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := e.st.SiteByID(site.ID)
	if got.App != "deploy" || got.ProxyURL != "http://127.0.0.1:"+itoa(d.Port) {
		t.Fatalf("site: %+v", got)
	}
	v := e.m.View(context.Background(), mustDep(t, e, d.ID))
	if v.Domain != "app.example.com" {
		t.Errorf("view domain %q", v.Domain)
	}
	if _, err := e.m.Attach(context.Background(), d.ID, "other.example.com"); err == nil {
		t.Error("second domain should be refused")
	}
	if err := e.m.Delete(context.Background(), d.ID, false); err != nil {
		t.Fatal(err)
	}
	if len(e.fs.deleted) != 1 || len(e.st.ListDeployments()) != 0 {
		t.Errorf("delete should remove the website and the app: %v", e.fs.deleted)
	}
	if !e.r.ran("docker rm -f appanel-web") || !e.r.ran("docker volume rm appanel-web-data") {
		t.Error("container and volume should be removed")
	}
	if _, err := os.Stat(e.m.envPath(d)); err == nil {
		t.Error("env file should be removed")
	}
}

func TestAttachFailureKeepsApp(t *testing.T) {
	e := newEnv(t)
	d, _, _ := e.m.Create(context.Background(), Input{Name: "web", Kind: "docker", Image: "nginx", ContainerPort: 80})
	e.fs.fail = sites.ErrNginxMissing
	if _, err := e.m.Attach(context.Background(), d.ID, "a.example.com"); !errors.Is(err, sites.ErrNginxMissing) {
		t.Fatalf("got %v", err)
	}
	if mustDep(t, e, d.ID).SiteID != 0 {
		t.Error("no site should be linked")
	}
}

func TestDeleteFilesStaysInsideAppsRoot(t *testing.T) {
	e := newEnv(t)
	outside := t.TempDir()
	_ = os.WriteFile(filepath.Join(outside, "keep"), []byte("x"), 0o600)
	d, _ := e.st.CreateDeployment(store.Deployment{Name: "evil", Kind: "node", Dir: outside, Port: 20000})
	if err := e.m.Delete(context.Background(), d.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Error("a folder outside the apps root must never be deleted")
	}
	in := filepath.Join(e.m.AppsRoot, "ok")
	_ = os.MkdirAll(in, 0o755)
	d2, _ := e.st.CreateDeployment(store.Deployment{Name: "ok", Kind: "node", Dir: in, Port: 20001})
	_ = e.m.Delete(context.Background(), d2.ID, true)
	if _, err := os.Stat(in); err == nil {
		t.Error("app folder should be deleted")
	}
}

func TestInstallRuntime(t *testing.T) {
	e := newEnv(t)
	if _, err := e.m.InstallRuntime(context.Background(), "node"); err != nil {
		t.Fatal(err)
	}
	if !e.r.ran("install -y nodejs") {
		t.Errorf("got %v", e.r.cmds)
	}
	if _, err := e.m.InstallRuntime(context.Background(), "docker"); err != nil || !e.r.ran("systemctl enable --now docker") {
		t.Errorf("docker: %v %v", err, e.r.cmds)
	}
	if _, err := e.m.InstallRuntime(context.Background(), "rm -rf"); err == nil {
		t.Error("unknown runtime must be refused")
	}
}

func mustDep(t *testing.T, e *env, id int64) store.Deployment {
	t.Helper()
	d, err := e.st.DeploymentByID(id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestUpdateEnvMergeKeepsOtherVariables(t *testing.T) {
	e := newEnv(t)
	d, _, err := e.m.Create(context.Background(), Input{Name: "py2", Kind: "python", StartCmd: "gunicorn app:app -b 127.0.0.1:$PORT", Env: map[string]string{"SECRET": "keep", "OLD": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.m.Update(context.Background(), d.ID, Update{EnvMerge: map[string]string{"APP_URL": "https://a.example.com", "OLD": ""}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Env["SECRET"] != "keep" || got.Env["APP_URL"] != "https://a.example.com" {
		t.Fatalf("env: %v", got.Env)
	}
	if _, ok := got.Env["OLD"]; ok {
		t.Fatalf("OLD should be removed: %v", got.Env)
	}
}
