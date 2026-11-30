package server

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/ai"
	"github.com/usmanawa2153-beep/appanel/internal/store"
)

const maxContext = 12000

func (s *Server) registerAI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/ai", s.authed(s.handleAIGet))
	mux.HandleFunc("PUT /api/ai", s.authed(s.handleAIPut))
	mux.HandleFunc("POST /api/ai/test", s.authed(s.handleAITest))
	mux.HandleFunc("POST /api/ai/chat", s.authed(s.handleAIChat))
}

type aiView struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	BaseURL  string `json:"base_url"`
	KeySet   bool   `json:"key_set"`
	Ready    bool   `json:"ready"`
}

func (s *Server) aiView() aiView {
	c := s.st.Settings().AI
	return aiView{Provider: c.Provider, Model: c.Model, BaseURL: c.BaseURL, KeySet: c.APIKey != "", Ready: ai.Ready(c)}
}

func (s *Server) handleAIGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.aiView())
}

func (s *Server) handleAIPut(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider string  `json:"provider"`
		Model    string  `json:"model"`
		BaseURL  string  `json:"base_url"`
		APIKey   *string `json:"api_key"`
		Clear    bool    `json:"clear"`
	}
	if !decode(w, r, maxJSON, &in) {
		return
	}
	st := s.st.Settings()
	if in.Clear {
		st.AI = store.AIConfig{}
	} else {
		c := st.AI
		switch in.Provider {
		case store.AIAnthropic, store.AIOpenAI, store.AICustom:
		default:
			writeErr(w, http.StatusBadRequest, "choose Anthropic, OpenAI or a custom provider")
			return
		}
		if in.Provider != c.Provider {
			c.APIKey = "" // a key for one provider is never sent to another
		}
		c.Provider = in.Provider
		c.Model = strings.TrimSpace(in.Model)
		if c.Model == "" || len(c.Model) > 120 || strings.ContainsAny(c.Model, " \r\n") {
			writeErr(w, http.StatusBadRequest, "enter the model name, for example "+ai.DefaultModel(c.Provider))
			return
		}
		c.BaseURL = ""
		if c.Provider == store.AICustom {
			c.BaseURL = strings.TrimSpace(in.BaseURL)
			if err := ai.ValidBaseURL(c.BaseURL); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		if in.APIKey != nil && strings.TrimSpace(*in.APIKey) != "" {
			k := strings.TrimSpace(*in.APIKey)
			if len(k) > 400 || strings.ContainsAny(k, " \r\n") {
				writeErr(w, http.StatusBadRequest, "that API key does not look right")
				return
			}
			c.APIKey = k
		}
		if c.APIKey == "" && c.Provider != store.AICustom {
			writeErr(w, http.StatusBadRequest, "enter the API key")
			return
		}
		st.AI = c
	}
	if err := s.st.SetSettings(st); err != nil {
		logf("save ai settings: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not save")
		return
	}
	logf("AI provider settings changed by %s", userFrom(r).Username)
	writeJSON(w, http.StatusOK, s.aiView())
}

func (s *Server) handleAITest(w http.ResponseWriter, r *http.Request) {
	out, err := ai.Chat(r.Context(), s.st.Settings().AI, "Reply with the single word: ready", []ai.Msg{{Role: "user", Content: "Are you there?"}})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reply": strings.TrimSpace(out)})
}

type chatCtx struct {
	Type string `json:"type"` // "", "system", "app", "job"
	ID   string `json:"id"`
}

type chatIn struct {
	Messages []ai.Msg `json:"messages"`
	Context  chatCtx  `json:"context"`
}

// contextText gathers what the question is about. Everything is redacted and
// shortened before it is sent anywhere.
func (s *Server) contextText(ctx context.Context, c chatCtx) (string, string, error) {
	tail := func(t string) string {
		t = ai.Redact(t)
		if len(t) > maxContext {
			t = "…" + t[len(t)-maxContext:]
		}
		return t
	}
	switch c.Type {
	case "":
		return "", "", nil
	case "system":
		sn := s.sys.Snapshot()
		return fmt.Sprintf("Server %s, %s, kernel %s, %d cores. CPU %.0f%%. Memory %d of %d MB used. Disk %s %d of %d GB used. Load %.2f %.2f %.2f.",
			sn.Hostname, sn.OS, sn.Kernel, sn.Cores, sn.CPUPercent, sn.Mem.Used>>20, sn.Mem.Total>>20, sn.Disk.Path, sn.Disk.Used>>30, sn.Disk.Total>>30,
			sn.Load[0], sn.Load[1], sn.Load[2]), "server status", nil
	case "app":
		id, err := strconv.ParseInt(c.ID, 10, 64)
		if err != nil {
			return "", "", fmt.Errorf("choose an app")
		}
		d, err := s.st.DeploymentByID(id)
		if err != nil {
			return "", "", fmt.Errorf("that app no longer exists")
		}
		lctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		logs, err := s.dep.Logs(lctx, id, 150)
		if err != nil {
			return "", "", fmt.Errorf("could not read the app's logs")
		}
		return fmt.Sprintf("Recent logs of the %s app %q (start command: %s):\n%s", d.Kind, d.Name, d.StartCmd, tail(logs)), "logs of " + d.Name, nil
	case "job":
		s.jobs.mu.Lock()
		j := s.jobs.m[c.ID]
		s.jobs.mu.Unlock()
		if j == nil {
			return "", "", fmt.Errorf("that activity is gone (the panel restarted, or it is older than an hour)")
		}
		v := j.snapshot()
		return fmt.Sprintf("Activity %q finished with state %s. Error: %s\nLog:\n%s", v.Title, v.State, v.Error, tail(v.Log)), "activity “" + v.Title + "”", nil
	}
	return "", "", fmt.Errorf("unknown context")
}

func (s *Server) handleAIChat(w http.ResponseWriter, r *http.Request) {
	var in chatIn
	if !decode(w, r, 512<<10, &in) {
		return
	}
	cfg := s.st.Settings().AI
	if !ai.Ready(cfg) {
		writeErr(w, http.StatusBadRequest, "set up an AI provider first")
		return
	}
	ctxText, label, err := s.contextText(r.Context(), in.Context)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	sn := s.sys.Snapshot()
	system := "You are the assistant built into Appanel, a self-hosted hosting control panel for Ubuntu and Debian servers " +
		"(Nginx, Let's Encrypt, MySQL/MariaDB/PostgreSQL, systemd, Node.js/Python/Docker apps, PHP/WordPress, Cloudflare DNS). " +
		"The server is " + sn.Hostname + " (" + sn.OS + "). Answer in the language the user writes in. Be concise and practical: " +
		"say what is wrong, then the exact steps or commands to fix it. Put commands in fenced code blocks. " +
		"If the information is not enough, say what you need to see. Never ask the user for passwords or keys, and never invent facts about their server."
	msgs := append([]ai.Msg(nil), in.Messages...)
	if ctxText != "" && len(msgs) > 0 {
		// The context rides with the latest question only, so it is not repeated for every turn.
		last := &msgs[len(msgs)-1]
		last.Content = last.Content + "\n\n--- Context from the panel (" + label + ") ---\n" + ctxText
	}
	reply, err := ai.Chat(r.Context(), cfg, system, msgs)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reply": reply})
}
