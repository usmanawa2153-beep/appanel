package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/usmanawa2153-beep/appanel/internal/alerts"
	"github.com/usmanawa2153-beep/appanel/internal/store"
)

type testSender struct{ tg, mail int }

func (t *testSender) Telegram(context.Context, store.AlertConfig, string) error { t.tg++; return nil }
func (t *testSender) Email(context.Context, store.AlertConfig, string, string) error {
	t.mail++
	return nil
}

func TestAlertsAPI(t *testing.T) {
	ts := &testSender{}
	var srv *Server
	e := newEnvWith(t, func(s *Server) {
		srv = s
		eng := alerts.NewEngine(s.st, alerts.Sources{}, "h")
		eng.Send = ts
		s.SetAlerts(eng)
	})
	ck := e.login()
	res := e.do("GET", secret+"/api/alerts", nil, nil, false)
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated = %d", res.StatusCode)
	}
	put := func(body map[string]any) (*http.Response, alertView) {
		r := e.do("PUT", secret+"/api/alerts", body, ck, true)
		var v alertView
		if r.StatusCode == http.StatusOK {
			decodeBody(t, r, &v)
		} else {
			r.Body.Close()
		}
		return r, v
	}
	good := map[string]any{"telegram_token": "123456789:AAHabcdefghijklmnopqrstuvwxyz", "telegram_chat_id": "987654321",
		"smtp_host": "smtp.example.com", "smtp_port": 587, "smtp_security": "starttls", "smtp_user": "me@example.com", "smtp_pass": "s3cret",
		"email_to": "ops@example.com", "cpu_percent": 90, "mem_percent": 90, "disk_percent": 85, "ssl_days": 14, "app_down": true, "backup_fail": true}
	r, v := put(good)
	if r.StatusCode != http.StatusOK || !v.TelegramReady || !v.EmailReady || !v.TelegramTokenSet || !v.SMTPPassSet {
		t.Fatalf("save = %d %+v", r.StatusCode, v)
	}
	// Secrets are never returned.
	g := e.do("GET", secret+"/api/alerts", nil, ck, false)
	var raw strings.Builder
	buf := make([]byte, 4096)
	n, _ := g.Body.Read(buf)
	raw.Write(buf[:n])
	g.Body.Close()
	if strings.Contains(raw.String(), "AAHabc") || strings.Contains(raw.String(), "s3cret") {
		t.Error("secrets leaked to the browser")
	}
	// Saving again without secrets keeps them.
	again := map[string]any{"telegram_chat_id": "987654321", "smtp_host": "smtp.example.com", "smtp_port": 587, "smtp_security": "starttls",
		"smtp_user": "me@example.com", "email_to": "ops@example.com", "cpu_percent": 80}
	if _, v = put(again); !v.TelegramReady || !v.SMTPPassSet || v.CPUPercent != 80 {
		t.Errorf("secrets should be kept: %+v", v)
	}
	if srv.st.Settings().Alerts.SMTPPass != "s3cret" {
		t.Error("password lost")
	}
	// Validation.
	for name, mut := range map[string]map[string]any{
		"bad token":    {"telegram_token": "nope"},
		"bad chat":     {"telegram_chat_id": "abc"},
		"bad port":     {"smtp_port": 99999},
		"bad security": {"smtp_security": "magic"},
		"bad to":       {"email_to": "nobody"},
		"bad percent":  {"cpu_percent": 150},
		"bad ssl days": {"ssl_days": -1},
	} {
		b := map[string]any{}
		for k, x := range again {
			b[k] = x
		}
		for k, x := range mut {
			b[k] = x
		}
		if r, _ := put(b); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%s = %d", name, r.StatusCode)
		}
	}
	// Test messages.
	for _, ch := range []string{"telegram", "email"} {
		r := e.do("POST", secret+"/api/alerts/test/"+ch, nil, ck, true)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Errorf("test %s = %d", ch, r.StatusCode)
		}
	}
	if ts.tg != 1 || ts.mail != 1 {
		t.Errorf("sent tg=%d mail=%d", ts.tg, ts.mail)
	}
	r = e.do("POST", secret+"/api/alerts/test/sms", nil, ck, true)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown channel = %d", r.StatusCode)
	}
	// Clearing.
	if _, v = put(map[string]any{"clear_telegram": true, "clear_smtp_pass": true, "smtp_host": ""}); v.TelegramReady || v.EmailReady || v.SMTPPassSet {
		t.Errorf("clear: %+v", v)
	}
}
