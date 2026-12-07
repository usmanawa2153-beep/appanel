// Package deploy runs apps for the admin: Node.js and Python programs as
// systemd services under an unprivileged user, and Docker containers. It is
// the panel's process manager.
package deploy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/usmanawa2153-beep/appanel/internal/execx"
	"github.com/usmanawa2153-beep/appanel/internal/sites"
	"github.com/usmanawa2153-beep/appanel/internal/store"
)

// Errors with messages meant for the UI.
var (
	ErrNotFound = errors.New("app not found")
	ErrExists   = errors.New("an app with that name already exists")
)

// SiteOps is the part of the website manager that deploy needs.
type SiteOps interface {
	Create(ctx context.Context, in sites.CreateInput) (store.Site, error)
	Delete(ctx context.Context, id int64) error
}

// Manager creates, runs and removes deployments.
type Manager struct {
	Store     *store.Store
	Run       execx.Runner
	Sites     SiteOps
	AppsRoot  string // where Node/Python code lives
	UnitDir   string // systemd units
	EnvDir    string // per-app environment files (root only)
	ScriptDir string // per-app start scripts
	User      string // unprivileged account the apps run as
	LookPath  func(string) (string, error)
	PortFree  func(port int) bool

	mu sync.Mutex
}

// NewManager returns a Manager wired to the real system.
func NewManager(st *store.Store, ss SiteOps) *Manager {
	return &Manager{
		Store:     st,
		Run:       execx.Exec{},
		Sites:     ss,
		AppsRoot:  "/var/www/apps",
		UnitDir:   "/etc/systemd/system",
		EnvDir:    "/etc/appanel/apps",
		ScriptDir: "/usr/local/lib/appanel-apps",
		User:      "appanel-app",
		LookPath:  lookPath,
		PortFree:  portFree,
	}
}

func portFree(port int) bool {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

// ---- validation ----

var (
	nameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}[a-z0-9]$|^[a-z0-9]$`)
	envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	imageRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:@-]{0,199}$`)
	branchRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)
	repoRe   = regexp.MustCompile(`^https://[A-Za-z0-9._~:/?#@!$&()*+,;=%-]{4,300}$`)
	dataRe   = regexp.MustCompile(`^/[A-Za-z0-9._/-]{0,200}$`)
)

// Reserved environment names the panel sets or that change how processes load.
var reservedEnv = map[string]bool{"PORT": true, "LD_PRELOAD": true, "LD_LIBRARY_PATH": true, "HOME": true}

// Input is what the UI sends to create an app.
type Input struct {
	Name          string            `json:"name"`
	Kind          string            `json:"kind"`
	Repo          string            `json:"repo"`
	Branch        string            `json:"branch"`
	InstallCmd    string            `json:"install_cmd"`
	StartCmd      string            `json:"start_cmd"`
	Image         string            `json:"image"`
	ContainerPort int               `json:"container_port"`
	DataPath      string            `json:"data_path"`
	Port          int               `json:"port"`
	Env           map[string]string `json:"env"`
	OwnerID       int64             `json:"-"`
	// NodeMin is the lowest Node.js major version the app needs (0 = any).
	NodeMin int `json:"-"`
	// ExtraDirs are folders created for the app user, for example uploads.
	ExtraDirs []string `json:"-"`
}

func validCmd(s string) error {
	if len(s) > 500 {
		return errors.New("a command is too long (500 characters at most)")
	}
	if strings.ContainsAny(s, "\x00\r") {
		return errors.New("a command contains characters that are not allowed")
	}
	return nil
}

// ValidateEnv checks environment variables.
func ValidateEnv(env map[string]string) error {
	if len(env) > 100 {
		return errors.New("too many environment variables (100 at most)")
	}
	for k, v := range env {
		if !envKeyRe.MatchString(k) {
			return fmt.Errorf("%q is not a valid variable name (letters, digits and _ only)", k)
		}
		if reservedEnv[k] {
			return fmt.Errorf("%s is managed by Appanel and cannot be set here", k)
		}
		if strings.ContainsAny(v, "\x00\r\n") {
			return fmt.Errorf("the value of %s cannot contain line breaks", k)
		}
		if len(v) > 4000 {
			return fmt.Errorf("the value of %s is too long", k)
		}
	}
	return nil
}

func (in *Input) normalize() error {
	in.Name = strings.ToLower(strings.TrimSpace(in.Name))
	if !nameRe.MatchString(in.Name) {
		return errors.New("name: use 1 to 40 lowercase letters, digits and dashes")
	}
	in.Repo = strings.TrimSpace(in.Repo)
	in.Branch = strings.TrimSpace(in.Branch)
	in.InstallCmd = strings.TrimSpace(in.InstallCmd)
	in.StartCmd = strings.TrimSpace(in.StartCmd)
	in.Image = strings.TrimSpace(in.Image)
	in.DataPath = strings.TrimSpace(in.DataPath)
	if in.Port != 0 && (in.Port < 1024 || in.Port > 65535) {
		return errors.New("port must be between 1024 and 65535 (or empty to choose one for you)")
	}
	if err := ValidateEnv(in.Env); err != nil {
		return err
	}
	switch in.Kind {
	case store.DeployNode, store.DeployPython:
		if in.Repo != "" && !repoRe.MatchString(in.Repo) {
			return errors.New("repository: use an https:// Git URL")
		}
		if in.Branch != "" && !branchRe.MatchString(in.Branch) {
			return errors.New("branch name is not valid")
		}
		for _, c := range []string{in.InstallCmd, in.StartCmd} {
			if err := validCmd(c); err != nil {
				return err
			}
		}
		if in.Kind == store.DeployNode && in.StartCmd == "" {
			in.StartCmd = "npm start"
		}
		if in.Kind == store.DeployPython && in.StartCmd == "" {
			return errors.New("start command: say how to start the app, for example gunicorn app:app -b 127.0.0.1:$PORT")
		}
	case store.DeployDocker:
		if !imageRe.MatchString(in.Image) {
			return errors.New("image: use a Docker image name such as nginx:alpine or ghcr.io/user/app:1.2")
		}
		if in.ContainerPort < 1 || in.ContainerPort > 65535 {
			return errors.New("container port: the port the app listens on inside the container")
		}
		if in.DataPath != "" && !dataRe.MatchString(in.DataPath) {
			return errors.New("data folder must be an absolute path inside the container, such as /data")
		}
	default:
		return errors.New("kind must be node, python or docker")
	}
	return nil
}

// ---- naming ----

func unitName(d store.Deployment) string              { return "appanel-app-" + d.Name + ".service" }
func containerName(d store.Deployment) string         { return "appanel-" + d.Name }
func (m *Manager) unitPath(d store.Deployment) string { return filepath.Join(m.UnitDir, unitName(d)) }
func (m *Manager) envPath(d store.Deployment) string  { return filepath.Join(m.EnvDir, d.Name+".env") }
func (m *Manager) scriptPath(d store.Deployment) string {
	return filepath.Join(m.ScriptDir, d.Name+".sh")
}
func (m *Manager) codeDir(name string) string { return filepath.Join(m.AppsRoot, name) }

// ---- rendering (pure, tested) ----

func systemdQuote(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	return `"` + v + `"`
}

// RenderEnvFile returns the systemd EnvironmentFile for a Node/Python app.
func RenderEnvFile(d store.Deployment) string {
	var b strings.Builder
	b.WriteString("# Managed by Appanel. Edit the app in the panel instead.\n")
	fmt.Fprintf(&b, "PORT=%d\nHOST=127.0.0.1\n", d.Port)
	if d.Kind == store.DeployNode {
		b.WriteString("NODE_ENV=production\n")
	}
	if d.Kind == store.DeployPython {
		fmt.Fprintf(&b, "PATH=%s\n", systemdQuote(filepath.Join(d.Dir, ".venv", "bin")+":/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"))
		b.WriteString("PYTHONUNBUFFERED=1\n")
	}
	for _, k := range sortedKeys(d.Env) {
		fmt.Fprintf(&b, "%s=%s\n", k, systemdQuote(d.Env[k]))
	}
	return b.String()
}

// renderDockerEnv returns an --env-file for docker (raw KEY=value lines).
func renderDockerEnv(d store.Deployment) string {
	var b strings.Builder
	for _, k := range sortedKeys(d.Env) {
		fmt.Fprintf(&b, "%s=%s\n", k, d.Env[k])
	}
	return b.String()
}

// RenderScript returns the start script run by the unit.
func RenderScript(d store.Deployment) string {
	return "#!/bin/bash\n# Managed by Appanel.\nset -e\ncd " + shQuote(d.Dir) + "\nexec " + d.StartCmd + "\n"
}

// RenderUnit returns the systemd unit for a Node/Python app.
func (m *Manager) RenderUnit(d store.Deployment) string {
	return fmt.Sprintf(`# Managed by Appanel.
[Unit]
Description=Appanel app %s
After=network.target

[Service]
User=%s
WorkingDirectory=%s
EnvironmentFile=%s
ExecStart=/bin/bash %s
Restart=always
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
ProtectHome=true

[Install]
WantedBy=multi-user.target
`, d.Name, m.User, d.Dir, m.envPath(d), m.scriptPath(d))
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func sortedKeys(m map[string]string) []string {
	k := make([]string, 0, len(m))
	for key := range m {
		k = append(k, key)
	}
	sort.Strings(k)
	return k
}

// ---- runtimes ----

// Runtime describes a tool apps need.
type Runtime struct {
	Name      string `json:"name"`
	Label     string `json:"label"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
}

var runtimePkgs = map[string][]string{
	"node":   {"nodejs", "npm"},
	"python": {"python3", "python3-venv", "python3-pip"},
	"docker": {"docker.io"},
	"git":    {"git"},
}

func (m *Manager) version(ctx context.Context, bin string, args ...string) string {
	out, err := m.Run.Run(ctx, bin, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
}

// Runtimes reports what is installed.
func (m *Manager) Runtimes(ctx context.Context) []Runtime {
	has := func(bin string) bool { _, err := m.LookPath(bin); return err == nil }
	rs := []Runtime{
		{Name: "node", Label: "Node.js and npm", Installed: has("node") && has("npm")},
		{Name: "python", Label: "Python 3, venv and pip", Installed: has("python3")},
		{Name: "docker", Label: "Docker", Installed: has("docker")},
		{Name: "git", Label: "Git", Installed: has("git")},
	}
	for i := range rs {
		if !rs[i].Installed {
			continue
		}
		switch rs[i].Name {
		case "node":
			rs[i].Version = m.version(ctx, "node", "--version")
		case "python":
			rs[i].Version = m.version(ctx, "python3", "--version")
		case "docker":
			rs[i].Version = m.version(ctx, "docker", "--version")
		case "git":
			rs[i].Version = m.version(ctx, "git", "--version")
		}
	}
	return rs
}

// InstallRuntime installs a runtime.
func (m *Manager) InstallRuntime(ctx context.Context, name string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var log strings.Builder
	err := m.installRuntime(ctx, name, &log)
	return log.String(), err
}

const aptLock = "DPkg::Lock::Timeout=300"

// aptRun runs apt-get with a wait for the dpkg lock, so an install does not
// fail just because unattended-upgrades is busy.
func (m *Manager) aptRun(ctx context.Context, log *strings.Builder, args ...string) (string, error) {
	out, err := m.Run.Run(ctx, "apt-get", append([]string{"-o", aptLock}, args...)...)
	log.WriteString(execx.Tail(out, 2500) + "\n")
	return out, err
}

// installRuntime does the work; the caller holds m.mu.
func (m *Manager) installRuntime(ctx context.Context, name string, log *strings.Builder) error {
	pkgs, ok := runtimePkgs[name]
	if !ok {
		return errors.New("unknown runtime")
	}
	log.WriteString("== installing " + name + " ==\n")
	if out, err := m.aptRun(ctx, log, "update"); err != nil {
		return errors.New("apt-get update failed: " + execx.Tail(out, 600))
	}
	if name == "node" && m.installNodeSource(ctx, log) {
		return nil
	}
	args := append([]string{"install", "-y"}, pkgs...)
	if out, err := m.aptRun(ctx, log, args...); err != nil {
		return errors.New("install failed: " + execx.Tail(out, 600))
	}
	if name == "docker" {
		if o, e := m.Run.Run(ctx, "systemctl", "enable", "--now", "docker"); e != nil {
			return errors.New("docker installed but did not start: " + execx.Tail(o, 400))
		}
	}
	return nil
}

// installNodeSource installs a current Node.js LTS (with npm) from NodeSource.
// The version in Ubuntu and Debian is often too old for modern frameworks. It
// returns false when anything fails so the caller can fall back to the
// distribution package.
func (m *Manager) installNodeSource(ctx context.Context, log *strings.Builder) bool {
	log.WriteString("-- Node.js 22 from NodeSource --\n")
	if _, err := m.aptRun(ctx, log, "install", "-y", "ca-certificates", "curl", "gnupg"); err != nil {
		return false
	}
	out, err := m.Run.Run(ctx, "bash", "-c", "curl -fsSL https://deb.nodesource.com/setup_22.x | bash -")
	log.WriteString(execx.Tail(out, 1500) + "\n")
	if err != nil {
		log.WriteString("NodeSource setup failed; using the distribution package instead\n")
		return false
	}
	if _, err := m.aptRun(ctx, log, "install", "-y", "nodejs"); err != nil {
		log.WriteString("NodeSource install failed; using the distribution package instead\n")
		return false
	}
	return true
}

func nodeMajor(v string) int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	n := 0
	for _, c := range v {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// ensureRuntimes installs whatever the app needs and is missing. The caller
// holds m.mu. nodeMin is the lowest Node.js major version the app accepts.
func (m *Manager) ensureRuntimes(ctx context.Context, kind string, needGit bool, nodeMin int, log *strings.Builder) error {
	has := func(b string) bool { _, err := m.LookPath(b); return err == nil }
	need := func(name string, missing bool) error {
		if !missing {
			return nil
		}
		return m.installRuntime(ctx, name, log)
	}
	if needGit {
		if err := need("git", !has("git")); err != nil {
			return fmt.Errorf("Git is missing and could not be installed: %w", err)
		}
	}
	switch kind {
	case store.DeployNode:
		old := false
		if has("node") && nodeMin > 0 {
			old = nodeMajor(m.version(ctx, "node", "--version")) < nodeMin
		}
		if err := need("node", !has("node") || !has("npm") || old); err != nil {
			return fmt.Errorf("Node.js could not be installed: %w", err)
		}
		if !has("node") || !has("npm") {
			return errors.New("Node.js could not be installed: node or npm is still missing after the install")
		}
	case store.DeployPython:
		if err := need("python", !has("python3")); err != nil {
			return fmt.Errorf("Python could not be installed: %w", err)
		}
	case store.DeployDocker:
		if err := need("docker", !has("docker")); err != nil {
			return fmt.Errorf("Docker could not be installed: %w", err)
		}
	}
	return nil
}

func (m *Manager) pickPort(want int) (int, error) {
	used := map[int]bool{}
	for _, d := range m.Store.ListDeployments() {
		used[d.Port] = true
	}
	if want != 0 {
		if used[want] {
			return 0, fmt.Errorf("port %d is already used by another app", want)
		}
		if !m.PortFree(want) {
			return 0, fmt.Errorf("port %d is already in use on this server", want)
		}
		return want, nil
	}
	for p := 20000; p < 30000; p++ {
		if !used[p] && m.PortFree(p) {
			return p, nil
		}
	}
	return 0, errors.New("no free port found in 20000-29999")
}

func (m *Manager) ensureUser(ctx context.Context) error {
	if _, err := m.Run.Run(ctx, "id", "-u", m.User); err == nil {
		return nil
	}
	out, err := m.Run.Run(ctx, "useradd", "--system", "--home-dir", m.AppsRoot, "--shell", "/usr/sbin/nologin", m.User)
	if err != nil {
		return errors.New("could not create the app user: " + execx.Tail(out, 400))
	}
	return nil
}

// asUser runs a shell script in dir as the app user and returns its output.
func (m *Manager) asUser(ctx context.Context, dir, script string) (string, error) {
	return m.Run.Run(ctx, "runuser", "-u", m.User, "--", "env", "HOME="+dir, "bash", "-c", "cd "+shQuote(dir)+" && "+script)
}

func defaultInstall(d store.Deployment, hasLock bool) string {
	if d.InstallCmd != "" {
		return d.InstallCmd
	}
	if d.Kind == store.DeployNode {
		if hasLock {
			return "(npm ci --omit=dev || npm install --omit=dev)"
		}
		return "npm install --omit=dev"
	}
	return "python3 -m venv .venv && if [ -f requirements.txt ]; then .venv/bin/pip install -r requirements.txt; fi"
}

func (m *Manager) writeFiles(d store.Deployment) error {
	if err := os.MkdirAll(m.EnvDir, 0o700); err != nil {
		return err
	}
	if d.Kind == store.DeployDocker {
		return os.WriteFile(m.envPath(d), []byte(renderDockerEnv(d)), 0o600)
	}
	if err := os.MkdirAll(m.ScriptDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(m.envPath(d), []byte(RenderEnvFile(d)), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(m.scriptPath(d), []byte(RenderScript(d)), 0o755); err != nil {
		return err
	}
	return os.WriteFile(m.unitPath(d), []byte(m.RenderUnit(d)), 0o644)
}

func (m *Manager) systemctl(ctx context.Context, args ...string) error {
	out, err := m.Run.Run(ctx, "systemctl", args...)
	if err != nil {
		return fmt.Errorf("systemctl %s: %s", args[0], execx.Tail(out, 400))
	}
	return nil
}

// runDocker (re)creates the container from the deployment.
func (m *Manager) runDocker(ctx context.Context, d store.Deployment) error {
	name := containerName(d)
	_, _ = m.Run.Run(ctx, "docker", "rm", "-f", name)
	args := []string{"run", "-d", "--name", name, "--restart", "unless-stopped",
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", d.Port, d.ContainerPort), "--env-file", m.envPath(d)}
	if d.DataPath != "" {
		args = append(args, "-v", name+"-data:"+d.DataPath)
	}
	args = append(args, d.Image)
	out, err := m.Run.Run(ctx, "docker", args...)
	if err != nil {
		return errors.New("docker run failed: " + execx.Tail(out, 600))
	}
	return nil
}

// ---- lifecycle ----

// Create sets an app up and starts it. The log it returns is shown in the UI.
func (m *Manager) Create(ctx context.Context, in Input) (store.Deployment, string, error) {
	if err := in.normalize(); err != nil {
		return store.Deployment{}, "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var log strings.Builder
	if err := m.ensureRuntimes(ctx, in.Kind, in.Repo != "", in.NodeMin, &log); err != nil {
		return store.Deployment{}, log.String(), err
	}
	for _, d := range m.Store.ListDeployments() {
		if d.Name == in.Name {
			return store.Deployment{}, "", ErrExists
		}
	}
	port, err := m.pickPort(in.Port)
	if err != nil {
		return store.Deployment{}, "", err
	}
	d := store.Deployment{OwnerID: in.OwnerID, Name: in.Name, Kind: in.Kind, Repo: in.Repo, Branch: in.Branch,
		InstallCmd: in.InstallCmd, StartCmd: in.StartCmd, Image: in.Image, ContainerPort: in.ContainerPort,
		DataPath: in.DataPath, Port: port, Env: in.Env}

	if d.Kind == store.DeployDocker {
		out, err := m.Run.Run(ctx, "docker", "pull", d.Image)
		log.WriteString(execx.Tail(out, 3000) + "\n")
		if err != nil {
			return store.Deployment{}, log.String(), errors.New("could not pull the image: " + execx.Tail(out, 400))
		}
		if err := m.writeFiles(d); err != nil {
			return store.Deployment{}, log.String(), err
		}
		if err := m.runDocker(ctx, d); err != nil {
			_ = os.Remove(m.envPath(d))
			return store.Deployment{}, log.String(), err
		}
	} else {
		d.Dir = m.codeDir(d.Name)
		if err := m.ensureUser(ctx); err != nil {
			return store.Deployment{}, "", err
		}
		if _, err := os.Stat(d.Dir); err == nil {
			return store.Deployment{}, "", fmt.Errorf("%s already exists on this server; pick another name or remove it first", d.Dir)
		}
		if err := os.MkdirAll(d.Dir, 0o755); err != nil {
			return store.Deployment{}, "", err
		}
		fail := func(err error) (store.Deployment, string, error) {
			_ = os.RemoveAll(d.Dir)
			_ = os.Remove(m.envPath(d))
			_ = os.Remove(m.scriptPath(d))
			_ = os.Remove(m.unitPath(d))
			return store.Deployment{}, log.String(), err
		}
		if _, err := m.Run.Run(ctx, "chown", "-R", m.User+":"+m.User, d.Dir); err != nil {
			return fail(errors.New("could not set up the app folder"))
		}
		for _, x := range in.ExtraDirs {
			if err := os.MkdirAll(x, 0o755); err != nil {
				return fail(err)
			}
			if _, err := m.Run.Run(ctx, "chown", "-R", m.User+":"+m.User, x); err != nil {
				return fail(errors.New("could not set up " + x))
			}
		}
		if d.Repo != "" {
			args := []string{"clone", "--depth", "1"}
			if d.Branch != "" {
				args = append(args, "--branch", d.Branch)
			}
			args = append(args, "--", d.Repo, ".")
			out, err := m.Run.Run(ctx, "runuser", append([]string{"-u", m.User, "--", "env", "HOME=" + d.Dir, "git", "-C", d.Dir}, args...)...)
			log.WriteString(execx.Tail(out, 3000) + "\n")
			if err != nil {
				return fail(errors.New("git clone failed: " + execx.Tail(out, 500)))
			}
			out, err = m.asUser(ctx, d.Dir, defaultInstall(d, fileExists(filepath.Join(d.Dir, "package-lock.json"))))
			log.WriteString(execx.Tail(out, 4000) + "\n")
			if err != nil {
				return fail(errors.New("installing dependencies failed: " + execx.Tail(out, 500)))
			}
		}
		if err := m.writeFiles(d); err != nil {
			return fail(err)
		}
		if err := m.systemctl(ctx, "daemon-reload"); err != nil {
			return fail(err)
		}
		// Without a repository the folder is empty until the admin uploads their
		// code, so enable the service but do not start a crash loop.
		enable := []string{"enable", unitName(d)}
		if d.Repo != "" {
			enable = []string{"enable", "--now", unitName(d)}
		}
		if err := m.systemctl(ctx, enable...); err != nil {
			return fail(err)
		}
	}
	saved, err := m.Store.CreateDeployment(d)
	if err != nil {
		m.removeRuntime(ctx, d)
		if errors.Is(err, store.ErrExists) {
			return store.Deployment{}, log.String(), ErrExists
		}
		return store.Deployment{}, log.String(), err
	}
	return saved, log.String(), nil
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// removeRuntime stops and removes the service or container (not the code).
func (m *Manager) removeRuntime(ctx context.Context, d store.Deployment) {
	if d.Kind == store.DeployDocker {
		_, _ = m.Run.Run(ctx, "docker", "rm", "-f", containerName(d))
		_, _ = m.Run.Run(ctx, "docker", "volume", "rm", containerName(d)+"-data")
		_ = os.Remove(m.envPath(d))
		return
	}
	_, _ = m.Run.Run(ctx, "systemctl", "disable", "--now", unitName(d))
	_ = os.Remove(m.unitPath(d))
	_ = os.Remove(m.envPath(d))
	_ = os.Remove(m.scriptPath(d))
	_, _ = m.Run.Run(ctx, "systemctl", "daemon-reload")
}

// Update changes settings of an existing app and applies them.
type Update struct {
	StartCmd      *string           `json:"start_cmd"`
	InstallCmd    *string           `json:"install_cmd"`
	Image         *string           `json:"image"`
	ContainerPort *int              `json:"container_port"`
	Env           map[string]string `json:"env"`
	EnvSet        bool              `json:"env_set"`
	// EnvMerge sets or removes single variables and keeps every other one
	// (an empty value removes the variable). Unlike Env it never needs the
	// secrets that are already stored.
	EnvMerge map[string]string `json:"env_merge"`
}

// Update applies new settings and restarts the app.
func (m *Manager) Update(ctx context.Context, id int64, u Update) (store.Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, err := m.Store.DeploymentByID(id)
	if err != nil {
		return d, ErrNotFound
	}
	if u.StartCmd != nil && d.Kind != store.DeployDocker {
		c := strings.TrimSpace(*u.StartCmd)
		if err := validCmd(c); err != nil {
			return d, err
		}
		if c == "" {
			return d, errors.New("the start command cannot be empty")
		}
		d.StartCmd = c
	}
	if u.InstallCmd != nil && d.Kind != store.DeployDocker {
		c := strings.TrimSpace(*u.InstallCmd)
		if err := validCmd(c); err != nil {
			return d, err
		}
		d.InstallCmd = c
	}
	if d.Kind == store.DeployDocker {
		if u.Image != nil {
			img := strings.TrimSpace(*u.Image)
			if !imageRe.MatchString(img) {
				return d, errors.New("image name is not valid")
			}
			d.Image = img
		}
		if u.ContainerPort != nil {
			if *u.ContainerPort < 1 || *u.ContainerPort > 65535 {
				return d, errors.New("container port is not valid")
			}
			d.ContainerPort = *u.ContainerPort
		}
	}
	if u.EnvSet {
		if err := ValidateEnv(u.Env); err != nil {
			return d, err
		}
		d.Env = u.Env
	}
	if len(u.EnvMerge) > 0 {
		env := map[string]string{}
		for k, v := range d.Env {
			env[k] = v
		}
		for k, v := range u.EnvMerge {
			if v == "" {
				delete(env, k)
			} else {
				env[k] = v
			}
		}
		if err := ValidateEnv(env); err != nil {
			return d, err
		}
		d.Env = env
	}
	if err := m.writeFiles(d); err != nil {
		return d, err
	}
	if err := m.apply(ctx, d); err != nil {
		return d, err
	}
	if err := m.Store.UpdateDeployment(d); err != nil {
		return d, err
	}
	return d, nil
}

// apply makes the running app match d.
func (m *Manager) apply(ctx context.Context, d store.Deployment) error {
	if d.Kind == store.DeployDocker {
		return m.runDocker(ctx, d)
	}
	if err := m.systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	return m.systemctl(ctx, "restart", unitName(d))
}

// Action is start, stop, restart or redeploy.
func (m *Manager) Action(ctx context.Context, id int64, action string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, err := m.Store.DeploymentByID(id)
	if err != nil {
		return "", ErrNotFound
	}
	switch action {
	case "start", "stop", "restart":
		if d.Kind == store.DeployDocker {
			out, err := m.Run.Run(ctx, "docker", action, containerName(d))
			if err != nil {
				return "", errors.New("docker " + action + " failed: " + execx.Tail(out, 400))
			}
			return "", nil
		}
		return "", m.systemctl(ctx, action, unitName(d))
	case "redeploy":
		return m.redeploy(ctx, d)
	}
	return "", errors.New("unknown action")
}

func (m *Manager) redeploy(ctx context.Context, d store.Deployment) (string, error) {
	var log strings.Builder
	if err := m.ensureRuntimes(ctx, d.Kind, d.Repo != "", 0, &log); err != nil {
		return log.String(), err
	}
	if d.Kind == store.DeployDocker {
		out, err := m.Run.Run(ctx, "docker", "pull", d.Image)
		log.WriteString(execx.Tail(out, 3000))
		if err != nil {
			return log.String(), errors.New("could not pull the image: " + execx.Tail(out, 400))
		}
		return log.String(), m.runDocker(ctx, d)
	}
	if d.Repo != "" {
		out, err := m.Run.Run(ctx, "runuser", "-u", m.User, "--", "env", "HOME="+d.Dir, "git", "-C", d.Dir, "pull", "--ff-only")
		log.WriteString(execx.Tail(out, 3000) + "\n")
		if err != nil {
			return log.String(), errors.New("git pull failed: " + execx.Tail(out, 500))
		}
	}
	out, err := m.asUser(ctx, d.Dir, defaultInstall(d, fileExists(filepath.Join(d.Dir, "package-lock.json"))))
	log.WriteString(execx.Tail(out, 4000))
	if err != nil {
		return log.String(), errors.New("installing dependencies failed: " + execx.Tail(out, 500))
	}
	return log.String(), m.systemctl(ctx, "restart", unitName(d))
}

// Status of one app.
type Status struct {
	State    string `json:"state"` // running, stopped, failed, unknown
	Detail   string `json:"detail,omitempty"`
	Restarts int    `json:"restarts,omitempty"`
	Since    string `json:"since,omitempty"`
}

// StatusOf asks systemd or Docker how the app is doing.
func (m *Manager) StatusOf(ctx context.Context, d store.Deployment) Status {
	if d.Kind == store.DeployDocker {
		out, err := m.Run.Run(ctx, "docker", "inspect", "-f", "{{.State.Status}} {{.RestartCount}} {{.State.StartedAt}}", containerName(d))
		if err != nil {
			return Status{State: "unknown", Detail: "container not found"}
		}
		f := strings.Fields(out)
		if len(f) < 1 {
			return Status{State: "unknown"}
		}
		st := Status{State: map[string]string{"running": "running", "exited": "stopped", "created": "stopped", "dead": "failed", "restarting": "failed"}[f[0]], Detail: f[0]}
		if st.State == "" {
			st.State = "unknown"
		}
		if len(f) > 1 {
			st.Restarts, _ = strconv.Atoi(f[1])
		}
		if len(f) > 2 && st.State == "running" {
			st.Since = f[2]
		}
		return st
	}
	out, _ := m.Run.Run(ctx, "systemctl", "show", unitName(d), "-p", "ActiveState,SubState,NRestarts,ActiveEnterTimestamp")
	kv := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			kv[k] = strings.TrimSpace(v)
		}
	}
	st := Status{Detail: kv["SubState"], Since: kv["ActiveEnterTimestamp"]}
	st.Restarts, _ = strconv.Atoi(kv["NRestarts"])
	switch kv["ActiveState"] {
	case "active":
		st.State = "running"
	case "inactive":
		st.State = "stopped"
	case "failed":
		st.State = "failed"
	case "activating":
		st.State, st.Detail = "failed", "restarting: "+kv["SubState"]
	default:
		st.State = "unknown"
	}
	if kv["ActiveState"] == "" {
		st.Detail = "service not found"
	}
	if st.State != "running" {
		st.Since = ""
	}
	return st
}

// Logs returns the last lines the app wrote.
func (m *Manager) Logs(ctx context.Context, id int64, lines int) (string, error) {
	d, err := m.Store.DeploymentByID(id)
	if err != nil {
		return "", ErrNotFound
	}
	if lines < 1 || lines > 1000 {
		lines = 200
	}
	n := strconv.Itoa(lines)
	var out string
	if d.Kind == store.DeployDocker {
		out, err = m.Run.Run(ctx, "docker", "logs", "--tail", n, "--timestamps", containerName(d))
	} else {
		out, err = m.Run.Run(ctx, "journalctl", "-u", unitName(d), "-n", n, "--no-pager", "-o", "short-iso")
	}
	if err != nil && strings.TrimSpace(out) == "" {
		return "", errors.New("could not read the logs")
	}
	return out, nil
}

// ---- domain ----

// Attach publishes the app on a domain through an Nginx reverse proxy.
func (m *Manager) Attach(ctx context.Context, id int64, domain string) (store.Site, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, err := m.Store.DeploymentByID(id)
	if err != nil {
		return store.Site{}, ErrNotFound
	}
	if d.SiteID != 0 {
		return store.Site{}, errors.New("this app already has a domain; remove it first")
	}
	site, err := m.Sites.Create(ctx, sites.CreateInput{Domain: domain, Type: store.SiteProxy,
		ProxyURL: "http://127.0.0.1:" + strconv.Itoa(d.Port), OwnerID: d.OwnerID})
	if err != nil {
		return store.Site{}, err
	}
	site.App = "deploy"
	_ = m.Store.UpdateSite(site)
	d.SiteID = site.ID
	if err := m.Store.UpdateDeployment(d); err != nil {
		_ = m.Sites.Delete(ctx, site.ID)
		return store.Site{}, err
	}
	return site, nil
}

// Detach removes the app's domain.
func (m *Manager) Detach(ctx context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, err := m.Store.DeploymentByID(id)
	if err != nil {
		return ErrNotFound
	}
	return m.detachLocked(ctx, d)
}

func (m *Manager) detachLocked(ctx context.Context, d store.Deployment) error {
	if d.SiteID == 0 {
		return nil
	}
	if s, err := m.Store.SiteByID(d.SiteID); err == nil && s.App == "deploy" {
		if err := m.Sites.Delete(ctx, s.ID); err != nil {
			return err
		}
	}
	d.SiteID = 0
	return m.Store.UpdateDeployment(d)
}

// Delete removes an app, its domain and (optionally) its code.
func (m *Manager) Delete(ctx context.Context, id int64, deleteFiles bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, err := m.Store.DeploymentByID(id)
	if err != nil {
		return ErrNotFound
	}
	if err := m.detachLocked(ctx, d); err != nil {
		return err
	}
	m.removeRuntime(ctx, d)
	if deleteFiles && d.Dir != "" && filepath.Dir(d.Dir) == filepath.Clean(m.AppsRoot) {
		_ = os.RemoveAll(d.Dir)
	}
	return m.Store.DeleteDeployment(id)
}

// View is an app as the browser sees it. Environment values are not included.
type View struct {
	store.Deployment
	Env     map[string]string `json:"-"`
	EnvKeys []string          `json:"env_keys"`
	Status  Status            `json:"status"`
	Domain  string            `json:"domain,omitempty"`
	SSL     bool              `json:"ssl,omitempty"`
}

// View builds the browser view of d.
func (m *Manager) View(ctx context.Context, d store.Deployment) View {
	v := View{Deployment: d, EnvKeys: sortedKeys(d.Env), Status: m.StatusOf(ctx, d)}
	v.Deployment.Env = nil
	if d.SiteID != 0 {
		if s, err := m.Store.SiteByID(d.SiteID); err == nil {
			v.Domain, v.SSL = s.Domain, s.SSL
		}
	}
	return v
}

// List returns every app with its status.
func (m *Manager) List(ctx context.Context) []View {
	ds := m.Store.ListDeployments()
	out := make([]View, 0, len(ds))
	for _, d := range ds {
		out = append(out, m.View(ctx, d))
	}
	return out
}

func lookPath(name string) (string, error) {
	for _, dir := range strings.Split(os.Getenv("PATH")+":/usr/local/sbin:/usr/sbin:/sbin", ":") {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", os.ErrNotExist
}
