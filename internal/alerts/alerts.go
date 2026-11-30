// Package alerts watches the server and tells the admin on Telegram or by
// email when something needs attention, and again when it is fixed.
package alerts

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/store"
	"github.com/usmanawa2153-beep/appanel/internal/system"
)

// Sender delivers one message through one channel.
type Sender interface {
	Telegram(ctx context.Context, c store.AlertConfig, text string) error
	Email(ctx context.Context, c store.AlertConfig, subject, body string) error
}

// Sources are the things the engine reads. They are small funcs so tests can
// feed any state.
type Sources struct {
	System func() system.Snapshot
	// Certs returns the days left for each certificate, keyed by domain.
	Certs func() map[string]int
	// Apps returns the state of each deployed app, keyed by name.
	Apps func(ctx context.Context) map[string]string
}

// Engine evaluates the rules and sends notices.
type Engine struct {
	Store   *store.Store
	Src     Sources
	Send    Sender
	Now     func() time.Time
	Host    string
	mu      sync.Mutex
	since   map[string]time.Time // when a condition started to hold
	active  map[string]time.Time // conditions already announced, with the time
	lastErr string
}

// NewEngine returns an engine that sends with the real network senders.
func NewEngine(st *store.Store, src Sources, host string) *Engine {
	return &Engine{Store: st, Src: src, Send: NetSender{}, Now: time.Now, Host: host,
		since: map[string]time.Time{}, active: map[string]time.Time{}}
}

// Condition is one thing that is wrong right now.
type Condition struct {
	Key   string
	Title string
	Text  string
	// After is how long it must hold before it is announced (avoids spikes).
	After time.Duration
}

// Evaluate lists what is wrong under the given rules.
func Evaluate(c store.AlertConfig, snap system.Snapshot, certs map[string]int, apps map[string]string) []Condition {
	var out []Condition
	if c.CPUPercent > 0 && snap.CPUPercent >= float64(c.CPUPercent) {
		out = append(out, Condition{Key: "cpu", Title: "High CPU", After: 5 * time.Minute,
			Text: fmt.Sprintf("CPU has been at %.0f%% (limit %d%%).", snap.CPUPercent, c.CPUPercent)})
	}
	if c.MemPercent > 0 && snap.Mem.Total > 0 {
		p := float64(snap.Mem.Total-snap.Mem.Available) / float64(snap.Mem.Total) * 100
		if p >= float64(c.MemPercent) {
			out = append(out, Condition{Key: "mem", Title: "High memory use", After: 5 * time.Minute,
				Text: fmt.Sprintf("Memory is %.0f%% used (limit %d%%).", p, c.MemPercent)})
		}
	}
	if c.DiskPercent > 0 && snap.Disk.Total > 0 {
		p := float64(snap.Disk.Used) / float64(snap.Disk.Total) * 100
		if p >= float64(c.DiskPercent) {
			out = append(out, Condition{Key: "disk", Title: "Disk almost full", After: 2 * time.Minute,
				Text: fmt.Sprintf("%s is %.0f%% full (limit %d%%).", snap.Disk.Path, p, c.DiskPercent)})
		}
	}
	if c.SSLDays > 0 {
		names := make([]string, 0, len(certs))
		for d := range certs {
			names = append(names, d)
		}
		sort.Strings(names)
		for _, d := range names {
			if certs[d] <= c.SSLDays {
				txt := fmt.Sprintf("The certificate for %s expires in %d days.", d, certs[d])
				if certs[d] < 0 {
					txt = fmt.Sprintf("The certificate for %s expired %d days ago.", d, -certs[d])
				}
				out = append(out, Condition{Key: "ssl:" + d, Title: "SSL certificate expiring", Text: txt})
			}
		}
	}
	if c.AppDown {
		names := make([]string, 0, len(apps))
		for n := range apps {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			if apps[n] == "failed" {
				out = append(out, Condition{Key: "app:" + n, Title: "App is failing", After: time.Minute,
					Text: fmt.Sprintf("The app %q keeps crashing or is not running.", n)})
			}
		}
	}
	return out
}

// Enabled reports whether at least one channel is set up.
func Enabled(c store.AlertConfig) bool { return c.TelegramReady() || c.EmailReady() }

// Tick evaluates once and sends what changed. It is called every minute.
func (e *Engine) Tick(ctx context.Context) {
	cfg := e.Store.Settings().Alerts
	if !Enabled(cfg) {
		return
	}
	var certs map[string]int
	var apps map[string]string
	if e.Src.Certs != nil {
		certs = e.Src.Certs()
	}
	if e.Src.Apps != nil && cfg.AppDown {
		apps = e.Src.Apps(ctx)
	}
	var snap system.Snapshot
	if e.Src.System != nil {
		snap = e.Src.System()
	}
	now := e.Now()
	conds := Evaluate(cfg, snap, certs, apps)

	e.mu.Lock()
	holding := map[string]bool{}
	var fire []Condition
	for _, c := range conds {
		holding[c.Key] = true
		if _, ok := e.since[c.Key]; !ok {
			e.since[c.Key] = now
		}
		last, announced := e.active[c.Key]
		if now.Sub(e.since[c.Key]) < c.After {
			continue
		}
		if !announced || now.Sub(last) >= cfg.Repeat() {
			e.active[c.Key] = now
			fire = append(fire, c)
		}
	}
	var fixed []string
	for k := range e.since {
		if !holding[k] {
			delete(e.since, k)
			if _, was := e.active[k]; was {
				delete(e.active, k)
				fixed = append(fixed, k)
			}
		}
	}
	e.mu.Unlock()

	for _, c := range fire {
		e.notify(ctx, cfg, "⚠ "+c.Title, c.Text)
	}
	sort.Strings(fixed)
	for _, k := range fixed {
		e.notify(ctx, cfg, "✅ Back to normal", resolvedText(k))
	}
}

func resolvedText(key string) string {
	switch {
	case key == "cpu":
		return "CPU is back below the limit."
	case key == "mem":
		return "Memory use is back below the limit."
	case key == "disk":
		return "Disk use is back below the limit."
	case strings.HasPrefix(key, "ssl:"):
		return "The certificate for " + strings.TrimPrefix(key, "ssl:") + " is renewed."
	case strings.HasPrefix(key, "app:"):
		return "The app " + strings.TrimPrefix(key, "app:") + " is running again."
	}
	return key + " is fine again."
}

// Notify sends a one-off message on every configured channel (for example a
// failed backup, which is reported by the backup command, not by the watcher).
func (e *Engine) Notify(ctx context.Context, title, text string) error {
	cfg := e.Store.Settings().Alerts
	if !Enabled(cfg) {
		return errors.New("no alert channel is set up")
	}
	return e.notify(ctx, cfg, title, text)
}

func (e *Engine) notify(ctx context.Context, cfg store.AlertConfig, title, text string) error {
	host := e.Host
	if host == "" {
		host = "server"
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var errs []string
	if cfg.TelegramReady() {
		if err := e.Send.Telegram(ctx, cfg, title+"\n"+text+"\n— "+host); err != nil {
			errs = append(errs, "Telegram: "+err.Error())
		}
	}
	if cfg.EmailReady() {
		if err := e.Send.Email(ctx, cfg, "["+host+"] "+title, text+"\n\n— Appanel on "+host); err != nil {
			errs = append(errs, "Email: "+err.Error())
		}
	}
	e.mu.Lock()
	e.lastErr = strings.Join(errs, "; ")
	e.mu.Unlock()
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// LastError is the most recent delivery problem, for the UI.
func (e *Engine) LastError() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastErr
}

// Run ticks every minute until ctx ends.
func (e *Engine) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.Tick(ctx)
		}
	}
}

// Test sends a test message on one channel ("telegram" or "email") and returns
// the real error, so the admin can fix the settings.
func (e *Engine) Test(ctx context.Context, channel string) error {
	cfg := e.Store.Settings().Alerts
	host := e.Host
	if host == "" {
		host = "server"
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch channel {
	case "telegram":
		if !cfg.TelegramReady() {
			return errors.New("save the bot token and chat ID first")
		}
		return e.Send.Telegram(ctx, cfg, "✅ Test message from Appanel on "+host)
	case "email":
		if !cfg.EmailReady() {
			return errors.New("save the mail server, the recipient and a From address first")
		}
		return e.Send.Email(ctx, cfg, "["+host+"] Test message", "This is a test message from Appanel on "+host+".")
	}
	return errors.New("unknown channel")
}
