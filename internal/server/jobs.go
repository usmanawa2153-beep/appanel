package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"sync"
	"time"
)

// A job is a long task (installing a runtime, building an app) that runs in
// the background. Doing it inside one request would hit the 100 second limit
// of proxies such as Cloudflare, so the browser polls the job instead.
type job struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	State   string    `json:"state"` // running, done, failed
	Steps   []string  `json:"steps"`
	Log     string    `json:"log"`
	Error   string    `json:"error,omitempty"`
	Result  any       `json:"result,omitempty"`
	Started time.Time `json:"started"`
	mu      sync.Mutex
}

type jobSet struct {
	mu sync.Mutex
	m  map[string]*job
}

func (j *job) snapshot() job {
	j.mu.Lock()
	defer j.mu.Unlock()
	return job{ID: j.ID, Title: j.Title, State: j.State, Steps: append([]string(nil), j.Steps...), Log: j.Log,
		Error: j.Error, Result: j.Result, Started: j.Started}
}

func (j *job) step(s string) {
	j.mu.Lock()
	j.Steps = append(j.Steps, s)
	j.mu.Unlock()
}

// startJob runs fn in the background while holding the app install lock. It
// returns false when another install is already running.
func (s *Server) startJob(title string, timeout time.Duration, fn func(ctx context.Context, j *job) (any, string, error)) (*job, bool) {
	if !s.appBusy.TryLock() {
		return nil, false
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	j := &job{ID: hex.EncodeToString(b), Title: title, State: "running", Started: time.Now()}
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
		res, log, err := fn(ctx, j)
		j.mu.Lock()
		defer j.mu.Unlock()
		j.Log = log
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
