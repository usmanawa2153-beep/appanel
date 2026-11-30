package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/ai"
)

func TestAssistantAPI(t *testing.T) {
	var sent struct {
		Messages []ai.Msg `json:"messages"`
	}
	var auth string
	prov := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&sent)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Check nginx -t"}}]}`))
	}))
	defer prov.Close()
	var srv *Server
	e := newEnvWith(t, func(s *Server) { srv = s })
	ck := e.login()
	put := func(b map[string]any) *http.Response { return e.do("PUT", secret+"/api/ai", b, ck, true) }

	if r := e.do("POST", secret+"/api/ai/chat", map[string]any{}, nil, true); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("anonymous chat = %d", r.StatusCode)
	}
	r := e.do("POST", secret+"/api/ai/chat", map[string]any{"messages": []ai.Msg{{Role: "user", Content: "hi"}}}, ck, true)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Errorf("chat before setup = %d", r.StatusCode)
	}
	for name, b := range map[string]map[string]any{
		"provider": {"provider": "skynet", "model": "m"},
		"model":    {"provider": "openai", "model": "", "api_key": "k"},
		"key":      {"provider": "openai", "model": "gpt-x"},
		"url":      {"provider": "custom", "model": "m", "base_url": "ftp://x"},
	} {
		r := put(b)
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("%s = %d", name, r.StatusCode)
		}
	}
	r = put(map[string]any{"provider": "custom", "model": "llama3", "base_url": prov.URL + "/v1", "api_key": "sk-secret-123"})
	var v aiView
	decodeBody(t, r, &v)
	if !v.Ready || !v.KeySet || v.Provider != "custom" {
		t.Fatalf("%+v", v)
	}
	g := e.do("GET", secret+"/api/ai", nil, ck, false)
	raw := new(strings.Builder)
	buf := make([]byte, 2048)
	n, _ := g.Body.Read(buf)
	raw.Write(buf[:n])
	g.Body.Close()
	if strings.Contains(raw.String(), "sk-secret") {
		t.Error("the API key leaked to the browser")
	}
	// Keeping the key when saving again; switching provider drops it.
	r = put(map[string]any{"provider": "custom", "model": "llama3.1", "base_url": prov.URL + "/v1"})
	decodeBody(t, r, &v)
	if !v.KeySet {
		t.Error("the key should be kept")
	}
	r = put(map[string]any{"provider": "openai", "model": "gpt-x"})
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Errorf("a key must not carry over to another provider: %d", r.StatusCode)
	}
	put(map[string]any{"provider": "custom", "model": "llama3", "base_url": prov.URL + "/v1", "api_key": "sk-secret-123"}).Body.Close()

	// Chat with app-less context and with a job log that holds a secret.
	j, _ := srv.startJob("Deploy x", 1e9*60, func(_ context.Context, j *job) (any, string, error) {
		j.addLine("npm ERR! DB_PASSWORD=hunter2 build failed")
		return nil, "", errors.New("build failed")
	})
	for i := 0; i < 100 && j.snapshot().State == "running"; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	r = e.do("POST", secret+"/api/ai/chat", map[string]any{
		"messages": []ai.Msg{{Role: "user", Content: "why did it fail?"}}, "context": map[string]string{"type": "job", "id": j.ID}}, ck, true)
	var cr struct {
		Reply string `json:"reply"`
	}
	decodeBody(t, r, &cr)
	if cr.Reply != "Check nginx -t" || auth != "Bearer sk-secret-123" {
		t.Fatalf("reply %q auth %q", cr.Reply, auth)
	}
	last := sent.Messages[len(sent.Messages)-1].Content
	if !strings.Contains(last, "build failed") || strings.Contains(last, "hunter2") || !strings.Contains(last, "[hidden]") {
		t.Errorf("context not redacted: %s", last)
	}
	if sent.Messages[0].Role != "system" || !strings.Contains(sent.Messages[0].Content, "Appanel") {
		t.Error("system prompt missing")
	}
	r = e.do("POST", secret+"/api/ai/chat", map[string]any{
		"messages": []ai.Msg{{Role: "user", Content: "x"}}, "context": map[string]string{"type": "job", "id": "nope"}}, ck, true)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Errorf("missing job context = %d", r.StatusCode)
	}
	// An API key cannot use the assistant (it costs money, and holds the provider key).
	kr := e.do("POST", secret+"/api/keys", map[string]any{"name": "ci", "scope": "full"}, ck, true)
	var kk struct {
		Key string `json:"key"`
	}
	decodeBody(t, kr, &kk)
	br := e.doBearer("POST", secret+"/api/ai/chat", kk.Key, map[string]any{})
	br.Body.Close()
	if br.StatusCode != http.StatusForbidden {
		t.Errorf("API key on the assistant = %d", br.StatusCode)
	}
	// Clearing.
	r = put(map[string]any{"clear": true})
	decodeBody(t, r, &v)
	if v.Ready || v.KeySet {
		t.Errorf("clear: %+v", v)
	}
}
