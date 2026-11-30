// Package ai talks to a language model: Anthropic, OpenAI, or any server that
// speaks the OpenAI chat API (OpenRouter, Ollama, LM Studio, vLLM, ...).
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/store"
)

// Msg is one chat message. Role is "user" or "assistant".
type Msg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Endpoints can be replaced in tests.
var (
	AnthropicBase = "https://api.anthropic.com"
	OpenAIBase    = "https://api.openai.com/v1"
)

// Limits keep one request small and cheap.
const (
	MaxMessages = 20
	MaxChars    = 24000
	MaxTokens   = 1500
)

// Defaults suggests a model for each provider.
func DefaultModel(provider string) string {
	switch provider {
	case store.AIAnthropic:
		return "claude-sonnet-5-5"
	case store.AIOpenAI:
		return "gpt-4o-mini"
	}
	return ""
}

// Ready reports whether the provider is fully set up.
func Ready(c store.AIConfig) bool {
	if c.APIKey == "" && c.Provider != store.AICustom {
		return false
	}
	if c.Model == "" {
		return false
	}
	switch c.Provider {
	case store.AIAnthropic, store.AIOpenAI:
		return true
	case store.AICustom:
		return c.BaseURL != ""
	}
	return false
}

// ValidBaseURL checks the address of a custom provider.
func ValidBaseURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return errors.New("the address must look like https://api.example.com/v1")
	}
	return nil
}

var secretLine = regexp.MustCompile(`(?i)((?:pass(?:word|wd)?|secret|token|api[_-]?key|auth[_-]?key|private[_-]?key|authorization)["']?\s*[:=]\s*["']?)[^\s"',;]+`)
var bearer = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)

// Redact hides values that look like passwords or tokens before text leaves
// the server.
func Redact(s string) string {
	s = bearer.ReplaceAllString(s, "${1}[hidden]")
	return secretLine.ReplaceAllString(s, "${1}[hidden]")
}

// Chat sends the conversation and returns the model's reply.
func Chat(ctx context.Context, c store.AIConfig, system string, msgs []Msg) (string, error) {
	if !Ready(c) {
		return "", errors.New("the AI provider is not set up yet")
	}
	if len(msgs) == 0 || len(msgs) > MaxMessages {
		return "", fmt.Errorf("a conversation needs 1 to %d messages", MaxMessages)
	}
	for i, m := range msgs {
		if (m.Role != "user" && m.Role != "assistant") || strings.TrimSpace(m.Content) == "" || len(m.Content) > MaxChars {
			return "", fmt.Errorf("message %d is empty, too long or has a wrong role", i+1)
		}
	}
	if msgs[len(msgs)-1].Role != "user" {
		return "", errors.New("the last message must be yours")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if c.Provider == store.AIAnthropic {
		return anthropic(ctx, c, system, msgs)
	}
	return openai(ctx, c, system, msgs)
}

func post(ctx context.Context, u string, hdr map[string]string, body any, out any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return errors.New("the provider address is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := (&http.Client{Timeout: 95 * time.Second}).Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return errors.New("the provider took too long to answer")
		}
		return errors.New("could not reach the provider")
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode >= 300 {
		var e struct {
			Error json.RawMessage `json:"error"`
		}
		msg := ""
		if json.Unmarshal(raw, &e) == nil && len(e.Error) > 0 {
			var o struct {
				Message string `json:"message"`
			}
			if json.Unmarshal(e.Error, &o) == nil && o.Message != "" {
				msg = o.Message
			} else {
				var s string
				if json.Unmarshal(e.Error, &s) == nil {
					msg = s
				}
			}
		}
		if msg == "" {
			msg = res.Status
		}
		if len(msg) > 300 {
			msg = msg[:300] + "…"
		}
		return fmt.Errorf("%s (HTTP %d)", msg, res.StatusCode)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("the provider sent an answer this panel does not understand")
	}
	return nil
}

func anthropic(ctx context.Context, c store.AIConfig, system string, msgs []Msg) (string, error) {
	var r struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	err := post(ctx, AnthropicBase+"/v1/messages", map[string]string{"x-api-key": c.APIKey, "anthropic-version": "2023-06-01"},
		map[string]any{"model": c.Model, "max_tokens": MaxTokens, "system": system, "messages": msgs}, &r)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	for _, p := range r.Content {
		if p.Type == "text" {
			sb.WriteString(p.Text)
		}
	}
	if strings.TrimSpace(sb.String()) == "" {
		return "", errors.New("the model returned no text")
	}
	return sb.String(), nil
}

func openai(ctx context.Context, c store.AIConfig, system string, msgs []Msg) (string, error) {
	base := OpenAIBase
	if c.Provider == store.AICustom {
		base = strings.TrimRight(c.BaseURL, "/")
	}
	all := append([]Msg{{Role: "system", Content: system}}, msgs...)
	hdr := map[string]string{}
	if c.APIKey != "" {
		hdr["Authorization"] = "Bearer " + c.APIKey
	}
	var r struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := post(ctx, base+"/chat/completions", hdr, map[string]any{"model": c.Model, "messages": all, "max_tokens": MaxTokens}, &r); err != nil {
		return "", err
	}
	if len(r.Choices) == 0 || strings.TrimSpace(r.Choices[0].Message.Content) == "" {
		return "", errors.New("the model returned no text")
	}
	return r.Choices[0].Message.Content, nil
}
