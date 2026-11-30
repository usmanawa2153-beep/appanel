package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/usmanawa2153-beep/appanel/internal/store"
)

func TestAnthropic(t *testing.T) {
	var gotKey, gotVer string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotVer = r.Header.Get("x-api-key"), r.Header.Get("anthropic-version")
		if r.URL.Path != "/v1/messages" {
			t.Errorf("path %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"Run "},{"type":"text","text":"nginx -t"}]}`))
	}))
	defer srv.Close()
	old := AnthropicBase
	AnthropicBase = srv.URL
	defer func() { AnthropicBase = old }()
	c := store.AIConfig{Provider: store.AIAnthropic, Model: "claude-x", APIKey: "sk-ant-1"}
	out, err := Chat(context.Background(), c, "be brief", []Msg{{Role: "user", Content: "why 502?"}})
	if err != nil || out != "Run nginx -t" {
		t.Fatalf("%q %v", out, err)
	}
	if gotKey != "sk-ant-1" || gotVer == "" || body["system"] != "be brief" || body["model"] != "claude-x" {
		t.Errorf("request: key=%s ver=%s body=%v", gotKey, gotVer, body)
	}
}

func TestOpenAIAndCustom(t *testing.T) {
	var auth string
	var body struct {
		Model    string `json:"model"`
		Messages []Msg  `json:"messages"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model == "bad" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"message":"Incorrect API key provided"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()
	c := store.AIConfig{Provider: store.AICustom, Model: "llama3", BaseURL: srv.URL + "/v1/"}
	out, err := Chat(context.Background(), c, "sys", []Msg{{Role: "user", Content: "hi"}})
	if err != nil || out != "ok" {
		t.Fatalf("%q %v", out, err)
	}
	if auth != "" {
		t.Errorf("a keyless local model must not get an auth header: %q", auth)
	}
	if len(body.Messages) != 2 || body.Messages[0].Role != "system" || body.Messages[0].Content != "sys" {
		t.Errorf("messages: %+v", body.Messages)
	}
	c.APIKey, c.Model = "k", "bad"
	if _, err := Chat(context.Background(), c, "s", []Msg{{Role: "user", Content: "hi"}}); err == nil || !strings.Contains(err.Error(), "Incorrect API key") {
		t.Errorf("provider error should be shown: %v", err)
	}
	if auth != "Bearer k" {
		t.Errorf("auth %q", auth)
	}
}

func TestValidation(t *testing.T) {
	c := store.AIConfig{Provider: store.AIOpenAI, Model: "m", APIKey: "k"}
	ctx := context.Background()
	for name, msgs := range map[string][]Msg{
		"none":     nil,
		"empty":    {{Role: "user", Content: " "}},
		"role":     {{Role: "system", Content: "x"}},
		"last":     {{Role: "assistant", Content: "x"}},
		"too long": {{Role: "user", Content: strings.Repeat("a", MaxChars+1)}},
		"too many": make([]Msg, MaxMessages+1),
	} {
		if _, err := Chat(ctx, c, "s", msgs); err == nil {
			t.Errorf("%s should be refused", name)
		}
	}
	if _, err := Chat(ctx, store.AIConfig{Provider: store.AIOpenAI}, "s", []Msg{{Role: "user", Content: "x"}}); err == nil {
		t.Error("unconfigured provider must fail")
	}
	if Ready(store.AIConfig{Provider: store.AICustom, Model: "m"}) {
		t.Error("custom needs an address")
	}
	if !Ready(store.AIConfig{Provider: store.AICustom, Model: "m", BaseURL: "http://localhost:11434/v1"}) {
		t.Error("custom without a key is fine")
	}
	for _, bad := range []string{"", "ftp://x", "http://", "javascript:alert(1)", "http://u:p@host/v1"} {
		if ValidBaseURL(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if ValidBaseURL("https://openrouter.ai/api/v1") != nil || ValidBaseURL("http://127.0.0.1:11434/v1") != nil {
		t.Error("good addresses refused")
	}
}

func TestRedact(t *testing.T) {
	in := "DB_PASSWORD=hunter2 api_key: abc123 Authorization: Bearer abcdefghijkl1234 \"token\": \"xyz\" ok=fine"
	out := Redact(in)
	for _, leak := range []string{"hunter2", "abc123", "abcdefghijkl1234", "xyz"} {
		if strings.Contains(out, leak) {
			t.Errorf("%q leaked: %s", leak, out)
		}
	}
	if !strings.Contains(out, "ok=fine") {
		t.Errorf("harmless text changed: %s", out)
	}
}
