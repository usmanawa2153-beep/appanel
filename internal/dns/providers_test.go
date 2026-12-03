package dns

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeHost mimics the shape of the DigitalOcean and Vultr DNS APIs.
type fakeHost struct {
	mu      sync.Mutex
	vultr   bool
	recs    []map[string]any
	nextID  int
	lastReq string
	auth    string
}

func (f *fakeHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auth = r.Header.Get("Authorization")
	f.lastReq = r.Method + " " + r.URL.Path
	if f.auth != "Bearer good-token-0123456789" {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"message":"Unable to authenticate you","error":"bad"}`))
		return
	}
	body, _ := io.ReadAll(r.Body)
	var in map[string]any
	_ = json.Unmarshal(body, &in)
	key, one := "domain_records", "domain_record"
	if f.vultr {
		key, one = "records", "record"
	}
	path := strings.TrimPrefix(r.URL.Path, "/v2")
	switch {
	case path == "/account":
		_, _ = w.Write([]byte(`{}`))
	case path == "/domains":
		if f.vultr {
			_, _ = w.Write([]byte(`{"domains":[{"domain":"example.com"}],"meta":{"links":{"next":""}}}`))
		} else {
			_, _ = w.Write([]byte(`{"domains":[{"name":"example.com"}]}`))
		}
	case path == "/domains/example.com/records" && r.Method == "GET":
		_ = json.NewEncoder(w).Encode(map[string]any{key: f.recs, "meta": map[string]any{"links": map[string]any{"next": ""}}})
	case path == "/domains/example.com/records" && r.Method == "POST":
		f.nextID++
		in["id"] = f.nextID
		if f.vultr {
			in["id"] = "uuid-" + string(rune('a'+f.nextID))
		}
		f.recs = append(f.recs, in)
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(map[string]any{one: in})
	case strings.HasPrefix(path, "/domains/example.com/records/"):
		id := strings.TrimPrefix(path, "/domains/example.com/records/")
		for i, rec := range f.recs {
			if idStr(rec["id"]) != id {
				continue
			}
			if r.Method == "DELETE" {
				f.recs = append(f.recs[:i], f.recs[i+1:]...)
				w.WriteHeader(204)
				return
			}
			for k, v := range in {
				rec[k] = v
			}
			if f.vultr {
				w.WriteHeader(204)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{one: rec})
			return
		}
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"message":"not found"}`))
	default:
		w.WriteHeader(404)
	}
}

func idStr(v any) string {
	b, _ := json.Marshal(v)
	return strings.Trim(string(b), `"`)
}

func TestRESTProviders(t *testing.T) {
	for _, kind := range []string{"digitalocean", "vultr"} {
		t.Run(kind, func(t *testing.T) {
			f := &fakeHost{vultr: kind == "vultr"}
			ts := httptest.NewServer(f)
			defer ts.Close()
			tok := "good-token-0123456789"
			p, err := NewProvider(kind, ts.URL+"/v2", func() string { return tok })
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if err := p.Verify(ctx); err != nil {
				t.Fatalf("verify: %v", err)
			}
			tok = "wrong"
			if err := p.Verify(ctx); err == nil || !strings.Contains(err.Error(), "rejected the token") {
				t.Fatalf("bad token error = %v", err)
			}
			tok = "good-token-0123456789"
			zs, err := p.Zones(ctx)
			if err != nil || len(zs) != 1 || zs[0].ID != "example.com" {
				t.Fatalf("zones = %v %v", zs, err)
			}
			// Point creates, then updates, then reports "already pointed".
			rec, how, err := p.PointToServer(ctx, "example.com", "www", "203.0.113.10", false)
			if err != nil || how != "created" || rec.Name != "www.example.com" {
				t.Fatalf("point = %+v %q %v", rec, how, err)
			}
			if _, how, _ = p.PointToServer(ctx, "example.com", "www.example.com", "203.0.113.10", false); how != "already pointed" {
				t.Errorf("repeat = %q", how)
			}
			if _, how, _ = p.PointToServer(ctx, "example.com", "www", "203.0.113.11", false); how != "updated" {
				t.Errorf("change = %q", how)
			}
			// Apex, TXT and MX round-trip in the panel's own (full name) form.
			if _, err := p.CreateRecord(ctx, "example.com", Record{Type: "A", Name: "@", Content: "203.0.113.12", TTL: 1}); err != nil {
				t.Fatal(err)
			}
			txt, err := p.CreateRecord(ctx, "example.com", Record{Type: "TXT", Name: "_acme", Content: "v=spf1 -all"})
			if err != nil || txt.Content != "v=spf1 -all" {
				t.Fatalf("txt = %+v %v", txt, err)
			}
			prio := 10
			if _, err := p.CreateRecord(ctx, "example.com", Record{Type: "MX", Name: "@", Content: "mail.example.com", Priority: &prio}); err != nil {
				t.Fatal(err)
			}
			recs, err := p.Records(ctx, "example.com")
			if err != nil || len(recs) != 4 {
				t.Fatalf("records = %v %v", recs, err)
			}
			names := map[string]bool{}
			for _, r := range recs {
				names[r.Type+" "+r.Name+" "+r.Content] = true
			}
			for _, want := range []string{"A example.com 203.0.113.12", "MX example.com mail.example.com", "TXT _acme.example.com v=spf1 -all", "A www.example.com 203.0.113.11"} {
				if !names[want] {
					t.Errorf("missing %q in %v", want, names)
				}
			}
			if err := p.DeleteRecord(ctx, "example.com", txt.ID); err != nil {
				t.Fatal(err)
			}
			if recs, _ = p.Records(ctx, "example.com"); len(recs) != 3 {
				t.Errorf("after delete = %d", len(recs))
			}
			// Unsupported types and bad ids never reach the host.
			if _, err := p.CreateRecord(ctx, "example.com", Record{Type: "SRV", Name: "_x", Content: "a.example.com"}); err == nil {
				t.Error("SRV accepted")
			}
			if err := p.DeleteRecord(ctx, "example.com", "../x"); err == nil {
				t.Error("bad id accepted")
			}
			if _, err := p.Records(ctx, "bad/zone"); err == nil {
				t.Error("bad zone accepted")
			}
		})
	}
}
