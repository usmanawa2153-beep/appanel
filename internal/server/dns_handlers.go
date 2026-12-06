package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/dns"
)

// SetDNSClient replaces the Cloudflare client (used by tests).
func (s *Server) SetDNSClient(c *dns.Client) { s.dns = c }

func (s *Server) dnsErr(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	var ae *dns.APIError
	switch {
	case errors.Is(err, dns.ErrNoToken):
		code = http.StatusPreconditionFailed
	case errors.As(err, &ae):
		code = http.StatusBadGateway
	}
	writeErr(w, code, err.Error())
}

func (s *Server) dnsCtx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 40*time.Second)
}

// providerID is the host the DNS page is working with.
func (s *Server) providerID() string {
	if id := s.st.Settings().DNSProvider; dns.ProviderName(id) != "" {
		return id
	}
	return "cloudflare"
}

func (s *Server) tokenFor(id string) string {
	st := s.st.Settings()
	if id == "cloudflare" {
		return st.CloudflareToken
	}
	return st.DNSTokens[id]
}

// prov returns a client for the active host.
func (s *Server) prov() dns.Provider {
	id := s.providerID()
	if id == "cloudflare" {
		return s.dns
	}
	p, _ := dns.NewProvider(id, s.dnsBase[id], func() string { return s.tokenFor(id) })
	return p
}

func (s *Server) handleDNSStatus(w http.ResponseWriter, _ *http.Request) {
	type row struct {
		dns.Info
		Configured bool `json:"configured"`
	}
	rows := []row{}
	for _, p := range dns.Providers() {
		rows = append(rows, row{p, s.tokenFor(p.ID) != ""})
	}
	id := s.providerID()
	writeJSON(w, http.StatusOK, map[string]any{"provider": id, "configured": s.tokenFor(id) != "", "providers": rows, "server_ip": dns.PublicIPv4()})
}

// handleDNSProvider chooses which host the DNS page manages.
func (s *Server) handleDNSProvider(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider string `json:"provider"`
	}
	if !decode(w, r, maxJSON, &in) {
		return
	}
	if dns.ProviderName(in.Provider) == "" {
		writeErr(w, http.StatusBadRequest, "unknown DNS provider")
		return
	}
	st := s.st.Settings()
	st.DNSProvider = in.Provider
	if err := s.st.SetSettings(st); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleDNSToken verifies a token with the host before saving it.
func (s *Server) handleDNSToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider string `json:"provider"`
		Token    string `json:"token"`
	}
	if !decode(w, r, maxJSON, &in) {
		return
	}
	id := in.Provider
	if id == "" {
		id = "cloudflare"
	}
	name := dns.ProviderName(id)
	if name == "" {
		writeErr(w, http.StatusBadRequest, "unknown DNS provider")
		return
	}
	tok := strings.TrimSpace(in.Token)
	if len(tok) < 20 || len(tok) > 300 || strings.ContainsAny(tok, " \t\r\n\"") {
		writeErr(w, http.StatusBadRequest, "that does not look like a "+name+" API token")
		return
	}
	var probe dns.Provider
	if id == "cloudflare" {
		probe = &dns.Client{BaseURL: s.dns.BaseURL, Token: func() string { return tok }, HTTP: s.dns.HTTP}
	} else {
		probe, _ = dns.NewProvider(id, s.dnsBase[id], func() string { return tok })
	}
	ctx, cancel := s.dnsCtx(r)
	defer cancel()
	if err := probe.Verify(ctx); err != nil {
		s.dnsErr(w, err)
		return
	}
	st := s.st.Settings()
	if id == "cloudflare" {
		st.CloudflareToken = tok
	} else {
		toks := map[string]string{}
		for k, v := range st.DNSTokens {
			toks[k] = v
		}
		toks[id] = tok
		st.DNSTokens = toks
	}
	st.DNSProvider = id
	if err := s.st.SetSettings(st); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save")
		return
	}
	logf("%s token saved by %s", id, userFrom(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDNSTokenDelete(w http.ResponseWriter, r *http.Request) {
	id := s.providerID()
	st := s.st.Settings()
	if id == "cloudflare" {
		st.CloudflareToken = ""
	} else {
		toks := map[string]string{}
		for k, v := range st.DNSTokens {
			if k != id {
				toks[k] = v
			}
		}
		st.DNSTokens = toks
	}
	if err := s.st.SetSettings(st); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save")
		return
	}
	logf("%s token removed by %s", id, userFrom(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDNSZones(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.dnsCtx(r)
	defer cancel()
	z, err := s.prov().Zones(ctx)
	if err != nil {
		s.dnsErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"zones": z})
}

func (s *Server) handleDNSRecords(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.dnsCtx(r)
	defer cancel()
	recs, err := s.prov().Records(ctx, s.zoneRef(ctx, r))
	if err != nil {
		s.dnsErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"records": recs})
}

func (s *Server) handleDNSCreate(w http.ResponseWriter, r *http.Request) {
	var in dns.Record
	if !decode(w, r, maxJSON, &in) {
		return
	}
	ctx, cancel := s.dnsCtx(r)
	defer cancel()
	rec, err := s.prov().CreateRecord(ctx, s.zoneRef(ctx, r), in)
	if err != nil {
		s.dnsErr(w, err)
		return
	}
	logf("dns record %s %s created by %s", rec.Type, rec.Name, userFrom(r).Username)
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleDNSUpdate(w http.ResponseWriter, r *http.Request) {
	var in dns.Record
	if !decode(w, r, maxJSON, &in) {
		return
	}
	ctx, cancel := s.dnsCtx(r)
	defer cancel()
	rec, err := s.prov().UpdateRecord(ctx, s.zoneRef(ctx, r), r.PathValue("id"), in)
	if err != nil {
		s.dnsErr(w, err)
		return
	}
	logf("dns record %s %s updated by %s", rec.Type, rec.Name, userFrom(r).Username)
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleDNSDelete(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.dnsCtx(r)
	defer cancel()
	if err := s.prov().DeleteRecord(ctx, s.zoneRef(ctx, r), r.PathValue("id")); err != nil {
		s.dnsErr(w, err)
		return
	}
	logf("dns record %s deleted by %s", r.PathValue("id"), userFrom(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDNSPoint(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name    string `json:"name"`
		IP      string `json:"ip"`
		Proxied bool   `json:"proxied"`
	}
	if !decode(w, r, maxJSON, &in) {
		return
	}
	ctx, cancel := s.dnsCtx(r)
	defer cancel()
	rec, how, err := s.prov().PointToServer(ctx, s.zoneRef(ctx, r), strings.TrimSpace(in.Name), strings.TrimSpace(in.IP), in.Proxied)
	if err != nil {
		s.dnsErr(w, err)
		return
	}
	logf("dns %s %s -> %s (%s) by %s", rec.Type, rec.Name, in.IP, how, userFrom(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{"record": rec, "result": how})
}

// zoneRef returns the provider's id for the zone in the URL. People and AI
// tools often pass the domain name (example.com) instead of the id, so a name
// is looked up in the zone list first.
func (s *Server) zoneRef(ctx context.Context, r *http.Request) string {
	z := r.PathValue("zone")
	if !strings.Contains(z, ".") {
		return z
	}
	zones, err := s.prov().Zones(ctx)
	if err != nil {
		return z
	}
	for _, c := range zones {
		if strings.EqualFold(c.Name, z) {
			return c.ID
		}
	}
	return z
}
