package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/execx"
)

func TestJobStreamsLiveLog(t *testing.T) {
	var srv *Server
	e := newEnvWith(t, func(s *Server) { srv = s })
	ck := e.login()
	release := make(chan struct{})
	j, ok := srv.startJob("Test job", time.Minute, func(ctx context.Context, j *job) (any, string, error) {
		j.step("Downloading")
		if _, err := (execx.Exec{}).Run(ctx, "sh", "-c", "echo fetching php8.3"); err != nil {
			return nil, "", err
		}
		<-release
		return map[string]any{"ok": true}, "", nil
	})
	if !ok {
		t.Fatal("job did not start")
	}
	if _, again := srv.startJob("Second", time.Minute, nil); again {
		t.Error("only one install may run at a time")
	}
	var v jobView
	for i := 0; i < 100; i++ {
		r := e.do("GET", secret+"/api/jobs/"+j.ID, nil, ck, false)
		decodeBody(t, r, &v)
		if strings.Contains(v.Log, "fetching php8.3") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if v.State != "running" || !strings.Contains(v.Log, "fetching php8.3") || !strings.Contains(v.Log, "== Downloading ==") {
		t.Fatalf("live log missing while running: %+v", v)
	}
	close(release)
	for i := 0; i < 100 && v.State == "running"; i++ {
		time.Sleep(20 * time.Millisecond)
		r := e.do("GET", secret+"/api/jobs/"+j.ID, nil, ck, false)
		decodeBody(t, r, &v)
	}
	if v.State != "done" || v.Ended.IsZero() {
		t.Fatalf("final: %+v", v)
	}
	r := e.do("GET", secret+"/api/jobs", nil, ck, false)
	var list struct {
		Jobs []jobView `json:"jobs"`
	}
	decodeBody(t, r, &list)
	if len(list.Jobs) == 0 || list.Jobs[0].Log != "" {
		t.Errorf("list should have jobs without logs: %+v", list)
	}
	r = e.do("GET", secret+"/api/jobs", nil, nil, false)
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated = %d", r.StatusCode)
	}
}
