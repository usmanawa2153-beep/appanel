package deploy

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/usmanawa2153-beep/appanel/internal/store"
)

// Field is a value the admin may type in when using a preset. Everything else
// is generated.
type Field struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Secret   bool   `json:"secret"`
	Required bool   `json:"required"`
	Help     string `json:"help,omitempty"`
}

// Preset is a ready-made app: repository, build, start command and the
// environment it needs.
type Preset struct {
	ID         string  `json:"id"`
	Label      string  `json:"label"`
	About      string  `json:"about"`
	Repo       string  `json:"repo"`
	Kind       string  `json:"kind"`
	NeedsMySQL bool    `json:"needs_mysql"`
	Fields     []Field `json:"fields"`
	AfterSetup string  `json:"after_setup"`
	InstallCmd string  `json:"-"`
	StartCmd   string  `json:"-"`
	NodeMin    int     `json:"-"`
}

// Presets lists the ready-made apps.
func Presets() []Preset {
	return []Preset{{
		ID:         "nexishare",
		Label:      "Nexishare (OpenBio)",
		About:      "Link-in-bio pages, short links, QR codes and analytics. Needs Node.js 20+ and MySQL; both are set up for you, and so are the database, the secret key and every setting.",
		Repo:       "https://github.com/misterusauk-star/Nexishare",
		Kind:       store.DeployNode,
		NeedsMySQL: true,
		Fields: []Field{
			{Key: "APP_NAME", Label: "Product name", Help: "Shown on every page. Default: Nexishare"},
			{Key: "APP_SUPPORT_EMAIL", Label: "Support email"},
			{Key: "GEOIP_TOKEN", Label: "ipinfo.io token", Secret: true, Help: "Optional. Lets country routes work behind a proxy."},
			{Key: "GOOGLE_SAFE_BROWSING_KEY", Label: "Google Safe Browsing key", Secret: true, Help: "Optional."},
		},
		AfterSetup: "Open /install on your domain to create the Super Admin account. SMTP and Google sign-in are set later in Admin > Settings.",
		// The build needs the dev dependencies, and a small server needs a
		// bigger heap limit (swap does the rest).
		InstallCmd: "export NODE_OPTIONS=--max-old-space-size=1536 && (npm ci || npm install) && npm run build",
		StartCmd:   "npm start",
		NodeMin:    20,
	}}
}

// PresetByID finds a preset.
func PresetByID(id string) (Preset, bool) {
	for _, p := range Presets() {
		if p.ID == id {
			return p, true
		}
	}
	return Preset{}, false
}

// PresetDB is what the preset needs to know about its database.
type PresetDB struct {
	Name, User, Password, Host string
	Port                       int
}

// BuildInput turns a preset plus the admin's answers into an Input. url is the
// public address (empty when no domain is attached yet).
func (m *Manager) BuildInput(p Preset, name, url string, answers map[string]string, db PresetDB) (Input, error) {
	allowed := map[string]bool{}
	for _, f := range p.Fields {
		allowed[f.Key] = true
	}
	env := map[string]string{}
	for k, v := range answers {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if !allowed[k] {
			return Input{}, errors.New(k + " is not a setting of this app")
		}
		env[k] = v
	}
	if p.ID == "nexishare" {
		b := make([]byte, 48)
		if _, err := rand.Read(b); err != nil {
			return Input{}, err
		}
		env["AUTH_SECRET"] = hex.EncodeToString(b)
		if env["APP_NAME"] == "" {
			env["APP_NAME"] = "Nexishare"
		}
		if url != "" {
			env["APP_URL"] = url
		}
		env["DB_HOST"] = db.Host
		env["DB_PORT"] = strconv.Itoa(db.Port)
		env["DB_NAME"] = db.Name
		env["DB_USER"] = db.User
		env["DB_PASSWORD"] = db.Password
		env["TRUST_PROXY"] = "true"
		env["NODE_ENV"] = "production"
		env["HOSTNAME"] = "127.0.0.1"
		env["UPLOAD_DIR"] = filepath.Join(m.AppsRoot, name+"-uploads")
	}
	in := Input{Name: name, Kind: p.Kind, Repo: p.Repo, InstallCmd: p.InstallCmd, StartCmd: p.StartCmd, Env: env, NodeMin: p.NodeMin}
	if d := env["UPLOAD_DIR"]; d != "" {
		in.ExtraDirs = []string{d}
	}
	return in, nil
}
