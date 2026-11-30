package alerts

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/store"
)

// NetSender talks to Telegram and to an SMTP server.
type NetSender struct{}

// telegramBase can be replaced in tests.
var telegramBase = "https://api.telegram.org"

func (NetSender) Telegram(ctx context.Context, c store.AlertConfig, text string) error {
	body, _ := json.Marshal(map[string]any{"chat_id": c.TelegramChatID, "text": text, "disable_web_page_preview": true})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, telegramBase+"/bot"+c.TelegramToken+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return errors.New("the bot token looks wrong")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return errors.New("could not reach Telegram")
	}
	defer res.Body.Close()
	var r struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&r)
	if !r.OK {
		if r.Description == "" {
			r.Description = res.Status
		}
		return errors.New(r.Description)
	}
	return nil
}

func (NetSender) Email(ctx context.Context, c store.AlertConfig, subject, body string) error {
	to, err := mail.ParseAddress(c.EmailTo)
	if err != nil {
		return errors.New("the recipient address is not valid")
	}
	from := c.EmailFrom
	if from == "" {
		from = c.SMTPUser
	}
	fa, err := mail.ParseAddress(from)
	if err != nil {
		return errors.New("the From address is not valid")
	}
	if strings.ContainsAny(subject, "\r\n") {
		subject = strings.NewReplacer("\r", " ", "\n", " ").Replace(subject)
	}
	msg := "From: " + fa.String() + "\r\nTo: " + to.String() + "\r\nSubject: " + mimeSubject(subject) +
		"\r\nDate: " + time.Now().Format(time.RFC1123Z) + "\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + body + "\r\n"
	return sendSMTP(ctx, c, fa.Address, to.Address, []byte(msg))
}

func mimeSubject(s string) string {
	for _, r := range s {
		if r > 126 {
			return mimeQ(s)
		}
	}
	return s
}

func mimeQ(s string) string {
	return "=?UTF-8?B?" + b64([]byte(s)) + "?="
}

func sendSMTP(ctx context.Context, c store.AlertConfig, from, to string, msg []byte) error {
	addr := net.JoinHostPort(c.SMTPHost, strconv.Itoa(c.SMTPPort))
	d := net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	var err error
	if c.SMTPSecurity == "ssl" {
		conn, err = tls.DialWithDialer(&d, "tcp", addr, &tls.Config{ServerName: c.SMTPHost})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("could not connect to %s", addr)
	}
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	cl, err := smtp.NewClient(conn, c.SMTPHost)
	if err != nil {
		return errors.New("the mail server did not answer like an SMTP server")
	}
	defer cl.Close()
	if c.SMTPSecurity == "starttls" {
		if ok, _ := cl.Extension("STARTTLS"); !ok {
			return errors.New("the server does not offer STARTTLS; choose another security setting")
		}
		if err := cl.StartTLS(&tls.Config{ServerName: c.SMTPHost}); err != nil {
			return errors.New("STARTTLS failed: " + err.Error())
		}
	}
	if c.SMTPUser != "" {
		if err := cl.Auth(smtp.PlainAuth("", c.SMTPUser, c.SMTPPass, c.SMTPHost)); err != nil {
			return errors.New("the mail server refused the login: " + err.Error())
		}
	}
	if err := cl.Mail(from); err != nil {
		return err
	}
	if err := cl.Rcpt(to); err != nil {
		return err
	}
	w, err := cl.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return cl.Quit()
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
