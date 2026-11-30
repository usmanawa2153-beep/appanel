package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The remote commands talk to a panel over its API with an API key, so they
// work from your laptop or a CI job as well as on the server itself.

type ctlConfig struct {
	URL      string `json:"url"`
	Key      string `json:"key"`
	Insecure bool   `json:"insecure,omitempty"`
}

func ctlConfigPath() string {
	d, err := os.UserConfigDir()
	if err != nil {
		d = os.TempDir()
	}
	return filepath.Join(d, "appanel", "cli.json")
}

func loadCtl(fs *flag.FlagSet, url, key *string, insecure *bool) (ctlConfig, error) {
	var c ctlConfig
	if b, err := os.ReadFile(ctlConfigPath()); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if v := os.Getenv("APPANEL_URL"); v != "" {
		c.URL = v
	}
	if v := os.Getenv("APPANEL_KEY"); v != "" {
		c.Key = v
	}
	if os.Getenv("APPANEL_INSECURE") == "1" {
		c.Insecure = true
	}
	if *url != "" {
		c.URL = *url
	}
	if *key != "" {
		c.Key = *key
	}
	if *insecure {
		c.Insecure = true
	}
	c.URL = strings.TrimRight(c.URL, "/")
	if c.URL == "" || c.Key == "" {
		return c, errors.New("not connected: run `appanel connect --url https://host/secret-path --key apk_…` (or set APPANEL_URL and APPANEL_KEY)")
	}
	return c, nil
}

type ctlClient struct {
	cfg ctlConfig
	hc  *http.Client
}

func newCtl(c ctlConfig) *ctlClient {
	tr := &http.Transport{}
	if c.Insecure {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // self-signed panel on localhost
	}
	return &ctlClient{cfg: c, hc: &http.Client{Timeout: 30 * time.Minute, Transport: tr}}
}

func (c *ctlClient) call(method, path string, body []byte) (int, []byte, error) {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	req, err := http.NewRequest(method, c.cfg.URL+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Key)
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	return res.StatusCode, b, err
}

func apiError(code int, b []byte) error {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error != "" {
		return fmt.Errorf("%s (HTTP %d)", e.Error, code)
	}
	return fmt.Errorf("HTTP %d", code)
}

func pretty(b []byte) string {
	var out bytes.Buffer
	if json.Indent(&out, b, "", "  ") == nil {
		return out.String()
	}
	return string(b)
}

func (c *ctlClient) getJSON(path string, v any) error {
	code, b, err := c.call("GET", path, nil)
	if err != nil {
		return err
	}
	if code >= 300 {
		return apiError(code, b)
	}
	return json.Unmarshal(b, v)
}

// cmdConnect saves the panel address and key for the other commands.
func cmdConnect(args []string) error {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	url := fs.String("url", "", "panel address including the secret path, e.g. https://panel.example.com/abc123")
	key := fs.String("key", "", "API key (create one in the panel under API)")
	insecure := fs.Bool("insecure", false, "accept a self-signed certificate")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := ctlConfig{URL: strings.TrimRight(*url, "/"), Key: *key, Insecure: *insecure}
	if cfg.URL == "" || cfg.Key == "" {
		return errors.New("both --url and --key are required")
	}
	var me struct {
		Username string `json:"username"`
	}
	if err := newCtl(cfg).getJSON("/api/me", &me); err != nil {
		return fmt.Errorf("could not sign in with that key: %w", err)
	}
	p := ctlConfigPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(cfg)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return err
	}
	fmt.Printf("Connected to %s as %s. Saved in %s\n", cfg.URL, me.Username, p)
	return nil
}

func ctlFlags(name string) (*flag.FlagSet, *string, *string, *bool) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	return fs, fs.String("url", "", "panel address (default: saved by `appanel connect`)"),
		fs.String("key", "", "API key"), fs.Bool("insecure", false, "accept a self-signed certificate")
}

// cmdAPI is the generic call: appanel api [-X METHOD] [-d JSON] /api/path
func cmdAPI(args []string) error {
	fs, url, key, ins := ctlFlags("api")
	method := fs.String("X", "GET", "HTTP method")
	data := fs.String("d", "", "JSON body (use @file to read a file)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: appanel api [-X METHOD] [-d JSON] /api/path")
	}
	cfg, err := loadCtl(fs, url, key, ins)
	if err != nil {
		return err
	}
	body := []byte(*data)
	if strings.HasPrefix(*data, "@") {
		if body, err = os.ReadFile((*data)[1:]); err != nil {
			return err
		}
	}
	code, b, err := newCtl(cfg).call(strings.ToUpper(*method), fs.Arg(0), body)
	if err != nil {
		return err
	}
	fmt.Println(pretty(b))
	if code >= 300 {
		return fmt.Errorf("HTTP %d", code)
	}
	return nil
}

type appRow struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Port   int    `json:"port"`
	Domain string `json:"domain"`
	Status struct {
		State string `json:"state"`
	} `json:"status"`
}

// cmdCtl handles the friendly commands: status, sites, apps, jobs.
func cmdCtl(name string, args []string) error {
	fs, url, key, ins := ctlFlags(name)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := loadCtl(fs, url, key, ins)
	if err != nil {
		return err
	}
	c := newCtl(cfg)
	rest := fs.Args()
	switch name {
	case "status":
		var s struct {
			Hostname      string                       `json:"hostname"`
			OS            string                       `json:"os"`
			CPUPercent    float64                      `json:"cpu_percent"`
			UptimeSeconds float64                      `json:"uptime_seconds"`
			Mem           struct{ Total, Used uint64 } `json:"mem"`
			Disk          struct{ Total, Used uint64 } `json:"disk"`
		}
		if err := c.getJSON("/api/system", &s); err != nil {
			return err
		}
		pct := func(u, t uint64) float64 {
			if t == 0 {
				return 0
			}
			return float64(u) / float64(t) * 100
		}
		fmt.Printf("%s (%s)\nCPU %.0f%%  memory %.0f%%  disk %.0f%%  up %.1f days\n", s.Hostname, s.OS, s.CPUPercent,
			pct(s.Mem.Used, s.Mem.Total), pct(s.Disk.Used, s.Disk.Total), s.UptimeSeconds/86400)
	case "sites":
		var r struct {
			Sites []struct {
				ID     int64  `json:"id"`
				Domain string `json:"domain"`
				Type   string `json:"type"`
				SSL    bool   `json:"ssl"`
			} `json:"sites"`
		}
		if err := c.getJSON("/api/sites", &r); err != nil {
			return err
		}
		for _, s := range r.Sites {
			fmt.Printf("%-6d %-36s %-8s ssl=%v\n", s.ID, s.Domain, s.Type, s.SSL)
		}
		if len(r.Sites) == 0 {
			fmt.Println("no websites")
		}
	case "jobs":
		var r struct {
			Jobs []struct {
				ID, Title, State, Error string
			} `json:"jobs"`
		}
		if err := c.getJSON("/api/jobs", &r); err != nil {
			return err
		}
		for _, j := range r.Jobs {
			fmt.Printf("%-18s %-8s %s %s\n", j.ID, j.State, j.Title, j.Error)
		}
	case "apps":
		var r struct {
			Apps []appRow `json:"apps"`
		}
		if err := c.getJSON("/api/deploy", &r); err != nil {
			return err
		}
		if len(rest) == 0 {
			for _, a := range r.Apps {
				where := a.Domain
				if where == "" {
					where = fmt.Sprintf("port %d", a.Port)
				}
				fmt.Printf("%-20s %-8s %-8s %s\n", a.Name, a.Kind, a.Status.State, where)
			}
			if len(r.Apps) == 0 {
				fmt.Println("no apps")
			}
			return nil
		}
		if len(rest) != 2 || !map[string]bool{"start": true, "stop": true, "restart": true, "redeploy": true}[rest[0]] {
			return errors.New("usage: appanel apps [start|stop|restart|redeploy NAME]")
		}
		for _, a := range r.Apps {
			if a.Name == rest[1] {
				code, b, err := c.call("POST", fmt.Sprintf("/api/deploy/%d/%s", a.ID, rest[0]), []byte("{}"))
				if err != nil {
					return err
				}
				if code >= 300 {
					return apiError(code, b)
				}
				fmt.Printf("%s: %s done\n", a.Name, rest[0])
				return nil
			}
		}
		return fmt.Errorf("no app named %q", rest[1])
	}
	return nil
}
