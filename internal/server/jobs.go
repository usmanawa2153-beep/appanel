package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/execx"
)

// A job is a long task (installing a runtime, building an app) that runs in
// the background. Doing it inside one request would hit the 100 second limit
// of proxies such as Cloudflare, so the browser polls the job instead.
type jobView struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	State   string    `json:"state"` // running, done, failed
	Steps   []string  `json:"steps"`
	Log     string    `json:"log"`
	Error   string    `json:"error,omitempty"`
	Result  any       `json:"result,omitempty"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitempty"`
}

type job struct {
	mu sync.Mutex
	jobView
}

type jobSet struct {
	mu sync.Mutex
	m  map[string]*job
}

func (j *job) snapshot() jobView {
	j.mu.Lock()
	defer j.mu.Unlock()
	v := j.jobView
	v.Steps = append([]string(nil), j.Steps...)
	return v
}

func (j *job) step(s string) {
	j.mu.Lock()
	j.Steps = append(j.Steps, s)
	j.Log += "\n== " + s + " ==\n"
	j.mu.Unlock()
}

const maxJobLog = 256 << 10

// addLine appends one line of live output; the oldest text is dropped when the
// log grows too long.
func (j *job) addLine(l string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Log += l + "\n"
	if len(j.Log) > maxJobLog {
		j.Log = "…\n" + j.Log[len(j.Log)-maxJobLog/2:]
	}
}

// startJob runs fn in the background while holding the app install lock. It
// returns false when another install is already running.
func (s *Server) startJob(title string, timeout time.Duration, fn func(ctx context.Context, j *job) (any, string, error)) (*job, bool) {
	if !s.appBusy.TryLock() {
		return nil, false
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	j := &job{jobView: jobView{ID: hex.EncodeToString(b), Title: title, State: "running", Started: time.Now()}}
	s.jobs.mu.Lock()
	if s.jobs.m == nil {
		s.jobs.m = map[string]*job{}
	}
	for id, o := range s.jobs.m {
		if o.State != "running" && time.Since(o.Started) > time.Hour {
			delete(s.jobs.m, id)
		}
	}
	s.jobs.m[j.ID] = j
	s.jobs.mu.Unlock()
	go func() {
		defer s.appBusy.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		ctx = execx.WithSink(ctx, j.addLine)
		res, log, err := fn(ctx, j)
		j.mu.Lock()
		defer j.mu.Unlock()
		// Commands that did not stream their output still show it at the end.
		if t := strings.TrimSpace(log); t != "" && !strings.Contains(j.Log, t) {
			j.Log += "\n" + t + "\n"
		}
		j.Ended = time.Now()
		if err != nil {
			j.State, j.Error = "failed", err.Error()
			return
		}
		j.State, j.Result = "done", res
	}()
	return j, true
}

func (s *Server) handleJob(w http.ResponseWriter, r *http.Request) {
	s.jobs.mu.Lock()
	j := s.jobs.m[r.PathValue("id")]
	s.jobs.mu.Unlock()
	if j == nil {
		writeErr(w, http.StatusNotFound, "job not found")
		return
	}
	writeJSON(w, http.StatusOK, j.snapshot())
}

// handleJobs lists recent jobs, newest first, without their logs.
func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) {
	s.jobs.mu.Lock()
	list := make([]jobView, 0, len(s.jobs.m))
	for _, j := range s.jobs.m {
		sn := j.snapshot()
		sn.Log, sn.Result = "", nil
		list = append(list, sn)
	}
	s.jobs.mu.Unlock()
	sort.Slice(list, func(a, b int) bool { return list[a].Started.After(list[b].Started) })
	writeJSON(w, http.StatusOK, map[string]any{"jobs": list})
}
