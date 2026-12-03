package dns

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
)

// Provider is what the panel needs from a DNS host. Cloudflare's Client
// implements it, and so do the simpler token-based hosts below.
type Provider interface {
	Verify(ctx context.Context) error
	Zones(ctx context.Context) ([]Zone, error)
	Records(ctx context.Context, zoneID string) ([]Record, error)
	CreateRecord(ctx context.Context, zoneID string, r Record) (Record, error)
	UpdateRecord(ctx context.Context, zoneID, recID string, r Record) (Record, error)
	DeleteRecord(ctx context.Context, zoneID, recID string) error
	PointToServer(ctx context.Context, zoneID, name, ip string, proxied bool) (Record, string, error)
}

// Info describes a provider to the UI.
type Info struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Proxy bool     `json:"proxy"` // supports Cloudflare-style proxying
	Types []string `json:"types"`
	Help  string   `json:"help"`
}

// Providers lists what can be connected, Cloudflare first.
func Providers() []Info {
	basic := []string{"A", "AAAA", "CNAME", "TXT", "MX", "NS"}
	return []Info{
		{"cloudflare", "Cloudflare", true, []string{"A", "AAAA", "CNAME", "TXT", "MX", "NS", "SRV", "CAA"},
			"Create a token at Cloudflare → My Profile → API Tokens, using the template “Edit zone DNS” (or permissions Zone:Read and DNS:Edit)."},
		{"digitalocean", "DigitalOcean", false, basic,
			"Create a personal access token at DigitalOcean → API → Tokens with read and write scope. Domains must already be added under Networking → Domains."},
		{"vultr", "Vultr", false, basic,
			"Enable the API at Vultr → Account → API, copy the key and allow this server's IP address. Domains must already be added under Products → DNS."},
	}
}

// ProviderName returns the display name of a provider id, or "".
func ProviderName(id string) string {
	for _, p := range Providers() {
		if p.ID == id {
			return p.Name
		}
	}
	return ""
}

// NewProvider builds a client for a token-based host. base overrides the API
// address (tests); pass "" for the real one.
func NewProvider(kind, base string, token func() string) (Provider, error) {
	h := &http.Client{Timeout: 20 * time.Second}
	switch kind {
	case "digitalocean":
		if base == "" {
			base = "https://api.digitalocean.com/v2"
		}
		return &restDNS{kind: kind, base: base, token: token, http: h}, nil
	case "vultr":
		if base == "" {
			base = "https://api.vultr.com/v2"
		}
		return &restDNS{kind: kind, base: base, token: token, http: h}, nil
	}
	return nil, fmt.Errorf("unknown DNS provider %q", kind)
}

var zoneRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// restDNS speaks to DigitalOcean and Vultr, whose DNS APIs are alike: zones
// are domain names, records have ids, names are relative to the zone.
type restDNS struct {
	kind, base string
	token      func() string
	http       *http.Client
}

func (c *restDNS) do(ctx context.Context, method, path string, body, out any) error {
	tok := strings.TrimSpace(c.token())
	if tok == "" {
		return ErrNoToken
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return &APIError{Status: 502, Message: "could not reach " + ProviderName(c.kind) + ": " + errMsg(err)}
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode >= 400 {
		var e struct {
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		msg := e.Message
		if msg == "" {
			msg = e.Error
		}
		if msg == "" {
			msg = res.Status
		}
		switch res.StatusCode {
		case 401, 403:
			msg = ProviderName(c.kind) + " rejected the token: " + msg
		}
		return &APIError{Status: res.StatusCode, Message: msg}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

func errMsg(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err.Error()
	}
	return err.Error()
}

func (c *restDNS) Verify(ctx context.Context) error {
	return c.do(ctx, "GET", "/account", nil, nil) // both hosts answer this for a valid token
}

func (c *restDNS) Zones(ctx context.Context) ([]Zone, error) {
	zones := []Zone{}
	if c.kind == "digitalocean" {
		for page := 1; page <= 20; page++ {
			var r struct {
				Domains []struct {
					Name string `json:"name"`
				} `json:"domains"`
			}
			if err := c.do(ctx, "GET", fmt.Sprintf("/domains?per_page=200&page=%d", page), nil, &r); err != nil {
				return nil, err
			}
			for _, d := range r.Domains {
				zones = append(zones, Zone{ID: d.Name, Name: d.Name, Status: "active"})
			}
			if len(r.Domains) < 200 {
				break
			}
		}
		return zones, nil
	}
	cursor := ""
	for page := 0; page < 20; page++ {
		var r struct {
			Domains []struct {
				Domain string `json:"domain"`
			} `json:"domains"`
			Meta struct {
				Links struct {
					Next string `json:"next"`
				} `json:"links"`
			} `json:"meta"`
		}
		if err := c.do(ctx, "GET", "/domains?per_page=500"+cursor, nil, &r); err != nil {
			return nil, err
		}
		for _, d := range r.Domains {
			zones = append(zones, Zone{ID: d.Domain, Name: d.Domain, Status: "active"})
		}
		if r.Meta.Links.Next == "" {
			break
		}
		cursor = "&cursor=" + url.QueryEscape(r.Meta.Links.Next)
	}
	return zones, nil
}

func checkZone(z string) error {
	if !zoneRe.MatchString(z) {
		return errors.New("invalid domain")
	}
	return nil
}

func checkRecID(id string) error {
	if id == "" || len(id) > 64 || strings.ContainsAny(id, "/?# \\") {
		return errors.New("invalid id")
	}
	return nil
}

// fqdn turns the provider's zone-relative name into a full one.
func fqdn(name, zone string) string {
	if name == "" || name == "@" || strings.EqualFold(name, zone) {
		return zone
	}
	if strings.HasSuffix(name, ".") {
		return strings.TrimSuffix(name, ".")
	}
	return name + "." + zone
}

// rel turns what the person typed into the zone-relative form.
func rel(name, zone string) string {
	name = strings.TrimSuffix(strings.TrimSpace(name), ".")
	if name == "" || name == "@" || strings.EqualFold(name, zone) {
		return "@"
	}
	if strings.HasSuffix(strings.ToLower(name), "."+strings.ToLower(zone)) {
		return name[:len(name)-len(zone)-1]
	}
	return name
}

type wireRec struct {
	ID       json.RawMessage `json:"id,omitempty"`
	Type     string          `json:"type"`
	Name     string          `json:"name"`
	Data     string          `json:"data"`
	TTL      int             `json:"ttl,omitempty"`
	Priority *int            `json:"priority,omitempty"`
}

func idString(raw json.RawMessage) string {
	s := strings.Trim(string(raw), `"`)
	return s
}

func (c *restDNS) fromWire(w wireRec, zone string) Record {
	data := w.Data
	switch w.Type {
	case "CNAME", "MX", "NS":
		if data == "@" {
			data = zone
		} else {
			data = strings.TrimSuffix(data, ".")
		}
	case "TXT":
		if c.kind == "vultr" && len(data) >= 2 && data[0] == '"' && data[len(data)-1] == '"' {
			data = data[1 : len(data)-1]
		}
	}
	name := w.Name
	if c.kind == "vultr" && name == "" {
		name = "@"
	}
	return Record{ID: idString(w.ID), Type: w.Type, Name: fqdn(name, zone), Content: data, TTL: w.TTL, Priority: w.Priority}
}

func (c *restDNS) toWire(r Record, zone string) wireRec {
	data := r.Content
	switch r.Type {
	case "CNAME", "MX", "NS":
		if !strings.HasSuffix(data, ".") && strings.Contains(data, ".") {
			data += "."
		}
	case "TXT":
		if c.kind == "vultr" && !(len(data) >= 2 && data[0] == '"' && data[len(data)-1] == '"') {
			data = `"` + strings.ReplaceAll(data, `"`, `\"`) + `"`
		}
	}
	ttl := r.TTL
	if ttl <= 1 {
		ttl = 3600
	}
	name := rel(r.Name, zone)
	if c.kind == "vultr" && name == "@" {
		name = ""
	}
	return wireRec{Type: r.Type, Name: name, Data: data, TTL: ttl, Priority: r.Priority}
}

func (c *restDNS) recPath(zone string) string {
	return "/domains/" + url.PathEscape(zone) + "/records"
}

func (c *restDNS) Records(ctx context.Context, zone string) ([]Record, error) {
	if err := checkZone(zone); err != nil {
		return nil, err
	}
	out := []Record{}
	if c.kind == "digitalocean" {
		for page := 1; page <= 20; page++ {
			var r struct {
				Records []wireRec `json:"domain_records"`
			}
			if err := c.do(ctx, "GET", fmt.Sprintf("%s?per_page=200&page=%d", c.recPath(zone), page), nil, &r); err != nil {
				return nil, err
			}
			for _, w := range r.Records {
				out = append(out, c.fromWire(w, zone))
			}
			if len(r.Records) < 200 {
				break
			}
		}
		return out, nil
	}
	cursor := ""
	for page := 0; page < 20; page++ {
		var r struct {
			Records []wireRec `json:"records"`
			Meta    struct {
				Links struct {
					Next string `json:"next"`
				} `json:"links"`
			} `json:"meta"`
		}
		if err := c.do(ctx, "GET", c.recPath(zone)+"?per_page=500"+cursor, nil, &r); err != nil {
			return nil, err
		}
		for _, w := range r.Records {
			out = append(out, c.fromWire(w, zone))
		}
		if r.Meta.Links.Next == "" {
			break
		}
		cursor = "&cursor=" + url.QueryEscape(r.Meta.Links.Next)
	}
	return out, nil
}

func (c *restDNS) checked(r Record) (Record, error) {
	r.Proxied = false
	r, err := Validate(r)
	if err != nil {
		return r, err
	}
	switch r.Type {
	case "SRV", "CAA":
		return r, errors.New(ProviderName(c.kind) + " records here can be A, AAAA, CNAME, TXT, MX or NS")
	}
	return r, nil
}

func (c *restDNS) CreateRecord(ctx context.Context, zone string, r Record) (Record, error) {
	if err := checkZone(zone); err != nil {
		return r, err
	}
	r, err := c.checked(r)
	if err != nil {
		return r, err
	}
	var out struct {
		DO    wireRec `json:"domain_record"`
		Vultr wireRec `json:"record"`
	}
	if err := c.do(ctx, "POST", c.recPath(zone), c.toWire(r, zone), &out); err != nil {
		return r, err
	}
	w := out.DO
	if c.kind == "vultr" {
		w = out.Vultr
	}
	return c.fromWire(w, zone), nil
}

func (c *restDNS) UpdateRecord(ctx context.Context, zone, id string, r Record) (Record, error) {
	if err := checkZone(zone); err != nil {
		return r, err
	}
	if err := checkRecID(id); err != nil {
		return r, err
	}
	r, err := c.checked(r)
	if err != nil {
		return r, err
	}
	method := "PUT"
	if c.kind == "vultr" {
		method = "PATCH"
	}
	var out struct {
		DO    wireRec `json:"domain_record"`
		Vultr wireRec `json:"record"`
	}
	if err := c.do(ctx, method, c.recPath(zone)+"/"+url.PathEscape(id), c.toWire(r, zone), &out); err != nil {
		return r, err
	}
	w := out.DO
	if c.kind == "vultr" {
		w = out.Vultr
	}
	if len(w.ID) == 0 { // Vultr answers 204
		r.ID = id
		r.Name = fqdn(rel(r.Name, zone), zone)
		return r, nil
	}
	return c.fromWire(w, zone), nil
}

func (c *restDNS) DeleteRecord(ctx context.Context, zone, id string) error {
	if err := checkZone(zone); err != nil {
		return err
	}
	if err := checkRecID(id); err != nil {
		return err
	}
	return c.do(ctx, "DELETE", c.recPath(zone)+"/"+url.PathEscape(id), nil, nil)
}

func (c *restDNS) PointToServer(ctx context.Context, zone, name, ip string, _ bool) (Record, string, error) {
	return pointByRecords(ctx, c, zone, zone, name, ip)
}

// pointByRecords is the generic "make name resolve to ip" for hosts without
// their own shortcut: update the A record that is there, create one if not,
// and refuse to replace a CNAME or AAAA silently.
func pointByRecords(ctx context.Context, p Provider, zoneID, zoneName, name, ip string) (Record, string, error) {
	want := Record{Type: "A", Name: name, Content: ip, TTL: 1}
	if _, err := Validate(want); err != nil {
		return want, "", err
	}
	recs, err := p.Records(ctx, zoneID)
	if err != nil {
		return want, "", err
	}
	full := fqdn(rel(name, zoneName), zoneName)
	for _, r := range recs {
		if !strings.EqualFold(r.Name, full) {
			continue
		}
		switch r.Type {
		case "A":
			if r.Content == ip {
				return r, "already pointed", nil
			}
			out, err := p.UpdateRecord(ctx, zoneID, r.ID, want)
			return out, "updated", err
		case "CNAME", "AAAA":
			return r, "", fmt.Errorf("%s already has a %s record; remove or change it first", full, r.Type)
		}
	}
	out, err := p.CreateRecord(ctx, zoneID, want)
	return out, "created", err
}
