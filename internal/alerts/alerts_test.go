package alerts

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/store"
	"github.com/usmanawa2153-beep/appanel/internal/system"
)

type fakeSender struct {
	mu   sync.Mutex
	tg   []string
	mail []string
}

func (f *fakeSender) Telegram(_ context.Context, _ store.AlertConfig, t string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tg = append(f.tg, t)
	return nil
}
func (f *fakeSender) Email(_ context.Context, _ store.AlertConfig, s, b string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mail = append(f.mail, s+"|"+b)
	return nil
}

func engine(t *testing.T, cfg store.AlertConfig, snap *system.Snapshot, now *time.Time) (*Engine, *fakeSender) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSettings(store.Settings{Alerts: cfg}); err != nil {
		t.Fatal(err)
	}
	fs := &fakeSender{}
	e := NewEngine(st, Sources{System: func() system.Snapshot { return *snap }}, "vps1")
	e.Send = fs
	e.Now = func() time.Time { return *now }
	return e, fs
}

func TestEvaluate(t *testing.T) {
	c := store.AlertConfig{CPUPercent: 90, MemPercent: 80, DiskPercent: 85, SSLDays: 14, AppDown: true}
	snap := system.Snapshot{CPUPercent: 95,
		Mem:  system.Mem{Total: 1000, Available: 100},
		Disk: system.Disk{Path: "/", Total: 100, Used: 90}}
	got := Evaluate(c, snap, map[string]int{"a.com": 5, "b.com": 60, "old.com": -2}, map[string]string{"web": "failed", "ok": "running"})
	keys := map[string]bool{}
	for _, x := range got {
		keys[x.Key] = true
	}
	for _, k := range []string{"cpu", "mem", "disk", "ssl:a.com", "ssl:old.com", "app:web"} {
		if !keys[k] {
			t.Errorf("missing %s in %v", k, keys)
		}
	}
	if keys["ssl:b.com"] || keys["app:ok"] {
		t.Errorf("healthy things reported: %v", keys)
	}
	if len(Evaluate(store.AlertConfig{}, snap, map[string]int{"a.com": 1}, nil)) != 0 {
		t.Error("rules at 0 are off")
	}
}

func TestTickAnnouncesOnceThenResolves(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	snap := system.Snapshot{CPUPercent: 99}
	e, fs := engine(t, store.AlertConfig{TelegramToken: "t", TelegramChatID: "1", CPUPercent: 90, SMTPHost: "h", SMTPPort: 25, EmailTo: "a@b.c", EmailFrom: "x@y.z"}, &snap, &now)
	ctx := context.Background()
	e.Tick(ctx) // starts holding, must last 5 minutes
	if len(fs.tg) != 0 {
		t.Fatalf("a spike must not alert: %v", fs.tg)
	}
	now = now.Add(6 * time.Minute)
	e.Tick(ctx)
	if len(fs.tg) != 1 || len(fs.mail) != 1 || !strings.Contains(fs.tg[0], "High CPU") || !strings.Contains(fs.tg[0], "vps1") {
		t.Fatalf("tg=%v mail=%v", fs.tg, fs.mail)
	}
	now = now.Add(time.Hour)
	e.Tick(ctx)
	if len(fs.tg) != 1 {
		t.Errorf("no repeat before 6h: %v", fs.tg)
	}
	now = now.Add(6 * time.Hour)
	e.Tick(ctx)
	if len(fs.tg) != 2 {
		t.Errorf("reminder after 6h: %v", fs.tg)
	}
	snap.CPUPercent = 10
	e.Tick(ctx)
	if len(fs.tg) != 3 || !strings.Contains(fs.tg[2], "Back to normal") {
		t.Errorf("resolved notice: %v", fs.tg)
	}
	e.Tick(ctx)
	if len(fs.tg) != 3 {
		t.Error("resolved is sent once")
	}
}

func TestTickIdleWithoutChannel(t *testing.T) {
	now := time.Now()
	snap := system.Snapshot{CPUPercent: 99}
	e, fs := engine(t, store.AlertConfig{CPUPercent: 90}, &snap, &now)
	e.Tick(context.Background())
	if len(fs.tg)+len(fs.mail) != 0 {
		t.Error("no channel, no messages")
	}
	if err := e.Notify(context.Background(), "x", "y"); err == nil {
		t.Error("Notify without a channel must say so")
	}
}

func TestTelegramSend(t *testing.T) {
	var got map[string]any
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&got)
		if got["chat_id"] == "bad" {
			_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	old := telegramBase
	telegramBase = srv.URL
	defer func() { telegramBase = old }()
	c := store.AlertConfig{TelegramToken: "123:abc", TelegramChatID: "42"}
	if err := (NetSender{}).Telegram(context.Background(), c, "hi"); err != nil {
		t.Fatal(err)
	}
	if path != "/bot123:abc/sendMessage" || got["text"] != "hi" || got["chat_id"] != "42" {
		t.Errorf("%s %v", path, got)
	}
	c.TelegramChatID = "bad"
	if err := (NetSender{}).Telegram(context.Background(), c, "hi"); err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Errorf("error should come from Telegram: %v", err)
	}
}

// A tiny SMTP server that records the message.
func TestEmailSend(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		rd := bufio.NewReader(conn)
		w := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		w("220 test")
		var data strings.Builder
		inData := false
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			l := strings.TrimRight(line, "\r\n")
			if inData {
				if l == "." {
					inData = false
					got <- data.String()
					w("250 ok")
					continue
				}
				data.WriteString(l + "\n")
				continue
			}
			switch {
			case strings.HasPrefix(l, "EHLO"), strings.HasPrefix(l, "HELO"):
				w("250 hello")
			case strings.HasPrefix(l, "DATA"):
				inData = true
				w("354 go")
			case strings.HasPrefix(l, "QUIT"):
				w("221 bye")
				return
			default:
				w("250 ok")
			}
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	c := store.AlertConfig{SMTPHost: "127.0.0.1", SMTPPort: addr.Port, SMTPSecurity: "none", EmailFrom: "panel@example.com", EmailTo: "me@example.com"}
	if err := (NetSender{}).Email(context.Background(), c, "[vps1] ⚠ High CPU", "CPU 99%"); err != nil {
		t.Fatal(err)
	}
	m := <-got
	for _, want := range []string{"To: <me@example.com>", "From: <panel@example.com>", "Subject: =?UTF-8?B?", "CPU 99%"} {
		if !strings.Contains(m, want) {
			t.Errorf("message lacks %q:\n%s", want, m)
		}
	}
	c.EmailTo = "not an address"
	if err := (NetSender{}).Email(context.Background(), c, "s", "b"); err == nil {
		t.Error("bad recipient must fail")
	}
}
