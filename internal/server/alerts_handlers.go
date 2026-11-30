package server

import (
	"context"
	"net/http"
	"net/mail"
	"regexp"
	"strings"

	"github.com/usmanawa2153-beep/appanel/internal/alerts"
)

var (
	tgTokenRe = regexp.MustCompile(`^[0-9]{5,}:[A-Za-z0-9_-]{20,}$`)
	tgChatRe  = regexp.MustCompile(`^(-?[0-9]{3,}|@[A-Za-z][A-Za-z0-9_]{4,})$`)
	hostRe    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)
)

// SetAlerts replaces the alert engine (used by tests).
func (s *Server) SetAlerts(e *alerts.Engine) { s.al = e }

func (s *Server) newAlerts() *alerts.Engine {
	return alerts.NewEngine(s.st, alerts.Sources{
		System: s.sys.Snapshot,
		Certs: func() map[string]int {
			out := map[string]int{}
			for _, v := range s.sites.List() {
				if v.Cert != nil {
					out[v.Domain] = v.Cert.DaysLeft
				}
			}
			return out
		},
		Apps: func(ctx context.Context) map[string]string {
			out := map[string]string{}
			for _, d := range s.st.ListDeployments() {
				v := s.dep.View(ctx, d)
				out[d.Name] = v.Status.State
			}
			return out
		},
	}, s.sys.Snapshot().Hostname)
}

type alertView struct {
	TelegramTokenSet bool   `json:"telegram_token_set"`
	TelegramChatID   string `json:"telegram_chat_id"`
	SMTPHost         string `json:"smtp_host"`
	SMTPPort         int    `json:"smtp_port"`
	SMTPSecurity     string `json:"smtp_security"`
	SMTPUser         string `json:"smtp_user"`
	SMTPPassSet      bool   `json:"smtp_pass_set"`
	EmailFrom        string `json:"email_from"`
	EmailTo          string `json:"email_to"`
	CPUPercent       int    `json:"cpu_percent"`
	MemPercent       int    `json:"mem_percent"`
	DiskPercent      int    `json:"disk_percent"`
	SSLDays          int    `json:"ssl_days"`
	AppDown          bool   `json:"app_down"`
	BackupFail       bool   `json:"backup_fail"`
	RepeatHours      int    `json:"repeat_hours"`
	TelegramReady    bool   `json:"telegram_ready"`
	EmailReady       bool   `json:"email_ready"`
	LastError        string `json:"last_error,omitempty"`
}

func (s *Server) alertView() alertView {
	c := s.st.Settings().Alerts
	if c.SMTPPort == 0 {
		c.SMTPPort = 587
	}
	if c.SMTPSecurity == "" {
		c.SMTPSecurity = "starttls"
	}
	if c.RepeatHours == 0 {
		c.RepeatHours = 6
	}
	return alertView{
		TelegramTokenSet: c.TelegramToken != "", TelegramChatID: c.TelegramChatID,
		SMTPHost: c.SMTPHost, SMTPPort: c.SMTPPort, SMTPSecurity: c.SMTPSecurity, SMTPUser: c.SMTPUser, SMTPPassSet: c.SMTPPass != "",
		EmailFrom: c.EmailFrom, EmailTo: c.EmailTo,
		CPUPercent: c.CPUPercent, MemPercent: c.MemPercent, DiskPercent: c.DiskPercent, SSLDays: c.SSLDays,
		AppDown: c.AppDown, BackupFail: c.BackupFail, RepeatHours: c.RepeatHours,
		TelegramReady: c.TelegramReady(), EmailReady: c.EmailReady(), LastError: s.al.LastError(),
	}
}

func (s *Server) registerAlerts(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/alerts", s.authed(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, s.alertView()) }))
	mux.HandleFunc("PUT /api/alerts", s.authed(s.handleAlertsPut))
	mux.HandleFunc("POST /api/alerts/test/{channel}", s.authed(s.handleAlertsTest))
}

type alertIn struct {
	TelegramToken  *string `json:"telegram_token"` // nil or empty keeps the saved one
	ClearTelegram  bool    `json:"clear_telegram"`
	TelegramChatID string  `json:"telegram_chat_id"`
	SMTPHost       string  `json:"smtp_host"`
	SMTPPort       int     `json:"smtp_port"`
	SMTPSecurity   string  `json:"smtp_security"`
	SMTPUser       string  `json:"smtp_user"`
	SMTPPass       *string `json:"smtp_pass"`
	ClearSMTPPass  bool    `json:"clear_smtp_pass"`
	EmailFrom      string  `json:"email_from"`
	EmailTo        string  `json:"email_to"`
	CPUPercent     int     `json:"cpu_percent"`
	MemPercent     int     `json:"mem_percent"`
	DiskPercent    int     `json:"disk_percent"`
	SSLDays        int     `json:"ssl_days"`
	AppDown        bool    `json:"app_down"`
	BackupFail     bool    `json:"backup_fail"`
	RepeatHours    int     `json:"repeat_hours"`
}

func okEmail(a string) bool {
	p, err := mail.ParseAddress(a)
	return err == nil && p.Address == a && !strings.ContainsAny(a, "\r\n")
}

func (s *Server) handleAlertsPut(w http.ResponseWriter, r *http.Request) {
	var in alertIn
	if !decode(w, r, maxJSON, &in) {
		return
	}
	old := s.st.Settings()
	c := old.Alerts
	bad := func(m string) { writeErr(w, http.StatusBadRequest, m) }

	// Telegram
	c.TelegramChatID = strings.TrimSpace(in.TelegramChatID)
	if in.ClearTelegram {
		c.TelegramToken, c.TelegramChatID = "", ""
	} else if in.TelegramToken != nil && strings.TrimSpace(*in.TelegramToken) != "" {
		t := strings.TrimSpace(*in.TelegramToken)
		if !tgTokenRe.MatchString(t) {
			bad("The bot token should look like 123456789:AAH… (copy it from @BotFather).")
			return
		}
		c.TelegramToken = t
	}
	if c.TelegramChatID != "" && !tgChatRe.MatchString(c.TelegramChatID) {
		bad("The chat ID is a number such as 123456789 (or -100… for a group), or @channelname.")
		return
	}
	if c.TelegramChatID != "" && c.TelegramToken == "" {
		bad("Add the bot token as well, or clear the chat ID.")
		return
	}

	// Email
	c.SMTPHost = strings.TrimSpace(in.SMTPHost)
	c.SMTPUser = strings.TrimSpace(in.SMTPUser)
	c.EmailFrom = strings.TrimSpace(in.EmailFrom)
	c.EmailTo = strings.TrimSpace(in.EmailTo)
	c.SMTPSecurity = in.SMTPSecurity
	c.SMTPPort = in.SMTPPort
	if c.SMTPHost != "" {
		if !hostRe.MatchString(c.SMTPHost) {
			bad("The mail server name is not valid.")
			return
		}
		if c.SMTPPort < 1 || c.SMTPPort > 65535 {
			bad("The mail server port must be between 1 and 65535 (587 is common).")
			return
		}
		if c.SMTPSecurity != "starttls" && c.SMTPSecurity != "ssl" && c.SMTPSecurity != "none" {
			bad("Choose STARTTLS, SSL/TLS or none.")
			return
		}
		if c.EmailTo == "" || !okEmail(c.EmailTo) {
			bad("Enter the email address that should receive alerts.")
			return
		}
		if c.EmailFrom != "" && !okEmail(c.EmailFrom) {
			bad("The From address is not valid.")
			return
		}
		if c.EmailFrom == "" && !okEmail(c.SMTPUser) {
			bad("Enter a From address (the login is not an email address).")
			return
		}
	} else {
		c.SMTPPort, c.SMTPSecurity, c.SMTPUser, c.EmailFrom, c.EmailTo = 0, "", "", "", ""
		c.SMTPPass = ""
	}
	if in.ClearSMTPPass {
		c.SMTPPass = ""
	} else if in.SMTPPass != nil && *in.SMTPPass != "" {
		if strings.ContainsAny(*in.SMTPPass, "\r\n") {
			bad("The password contains a line break.")
			return
		}
		c.SMTPPass = *in.SMTPPass
	}

	// Rules
	for _, x := range []struct {
		v    int
		name string
		max  int
	}{{in.CPUPercent, "CPU", 100}, {in.MemPercent, "Memory", 100}, {in.DiskPercent, "Disk", 100}, {in.SSLDays, "SSL days", 90}, {in.RepeatHours, "Reminder hours", 168}} {
		if x.v < 0 || x.v > x.max {
			bad(x.name + " must be between 0 and " + itoa(x.max) + ".")
			return
		}
	}
	c.CPUPercent, c.MemPercent, c.DiskPercent, c.SSLDays = in.CPUPercent, in.MemPercent, in.DiskPercent, in.SSLDays
	c.AppDown, c.BackupFail, c.RepeatHours = in.AppDown, in.BackupFail, in.RepeatHours

	old.Alerts = c
	if err := s.st.SetSettings(old); err != nil {
		logf("save alerts: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not save")
		return
	}
	logf("alert settings changed by %s", userFrom(r).Username)
	writeJSON(w, http.StatusOK, s.alertView())
}

func (s *Server) handleAlertsTest(w http.ResponseWriter, r *http.Request) {
	ch := r.PathValue("channel")
	if err := s.al.Test(r.Context(), ch); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
