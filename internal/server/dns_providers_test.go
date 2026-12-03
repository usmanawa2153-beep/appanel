package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDNSProviderSwitching(t *testing.T) {
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer do-token-0123456789abc" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"message":"nope"}`))
			return
		}
		switch r.URL.Path {
		case "/v2/account":
			_, _ = w.Write([]byte(`{}`))
		case "/v2/domains":
			_, _ = w.Write([]byte(`{"domains":[{"name":"example.org"}]}`))
		}
	}))
	defer host.Close()
	var srv *Server
	e := newEnvWith(t, func(s *Server) { srv = s })
	srv.dnsBase = map[string]string{"digitalocean": host.URL + "/v2"}
	ck := e.login()

	var st struct {
		Provider   string `json:"provider"`
		Configured bool   `json:"configured"`
		Providers  []struct {
			ID         string `json:"id"`
			Configured bool   `json:"configured"`
		} `json:"providers"`
	}
	decodeBody(t, e.do("GET", secret+"/api/dns", nil, ck, false), &st)
	if st.Provider != "cloudflare" || st.Configured || len(st.Providers) < 3 {
		t.Fatalf("initial status = %+v", st)
	}
	r := e.do("PUT", secret+"/api/dns/token", map[string]string{"provider": "digitalocean", "token": "wrong-token-0123456789abc"}, ck, true)
	r.Body.Close()
	if r.StatusCode == 200 {
		t.Fatal("a rejected token was saved")
	}
	r = e.do("PUT", secret+"/api/dns/token", map[string]string{"provider": "nonsense", "token": "do-token-0123456789abc"}, ck, true)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown provider = %d", r.StatusCode)
	}
	r = e.do("PUT", secret+"/api/dns/token", map[string]string{"provider": "digitalocean", "token": "do-token-0123456789abc"}, ck, true)
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("save token = %d", r.StatusCode)
	}
	decodeBody(t, e.do("GET", secret+"/api/dns", nil, ck, false), &st)
	if st.Provider != "digitalocean" || !st.Configured {
		t.Fatalf("after connect = %+v", st)
	}
	var zones struct {
		Zones []struct {
			Name string `json:"name"`
		} `json:"zones"`
	}
	decodeBody(t, e.do("GET", secret+"/api/dns/zones", nil, ck, false), &zones)
	if len(zones.Zones) != 1 || zones.Zones[0].Name != "example.org" {
		t.Errorf("zones = %+v", zones)
	}
	// Switching back to Cloudflare shows it as not connected; the saved token stays out of every response.
	r = e.do("PUT", secret+"/api/dns/provider", map[string]string{"provider": "cloudflare"}, ck, true)
	r.Body.Close()
	res := e.do("GET", secret+"/api/dns", nil, ck, false)
	var raw strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := res.Body.Read(buf)
		raw.Write(buf[:n])
		if err != nil {
			break
		}
	}
	res.Body.Close()
	if strings.Contains(raw.String(), "do-token") || !strings.Contains(raw.String(), `"provider":"cloudflare"`) || !strings.Contains(raw.String(), `"configured":false`) {
		t.Errorf("status = %s", raw.String())
	}
	r = e.do("PUT", secret+"/api/dns/provider", map[string]string{"provider": "digitalocean"}, ck, true)
	r.Body.Close()
	r = e.do("DELETE", secret+"/api/dns/token", nil, ck, true)
	r.Body.Close()
	decodeBody(t, e.do("GET", secret+"/api/dns", nil, ck, false), &st)
	if st.Configured {
		t.Error("token still saved after disconnect")
	}
}
