package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/smtp"
	"strings"
	"time"
)

type Sender interface {
	Send(ctx context.Context, to, subject, body string) error
}

type SMTP struct {
	Host string
	Port string
	User string
	Pass string
	From string
}

func (s SMTP) Send(ctx context.Context, to, subject, body string) error {
	if s.Host == "" || s.From == "" {
		return fmt.Errorf("smtp is not configured")
	}
	if badHeader(s.From) || badHeader(to) || badHeader(subject) {
		return fmt.Errorf("invalid mail header")
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(s.Host, s.Port))
	if err != nil {
		return err
	}
	client, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer client.Close()
	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(&tls.Config{ServerName: s.Host}); err != nil {
			return err
		}
	} else if s.User != "" {
		return fmt.Errorf("smtp server does not support STARTTLS")
	}
	if s.User != "" {
		if err := client.Auth(smtp.PlainAuth("", s.User, s.Pass, s.Host)); err != nil {
			return err
		}
	}
	if err := client.Mail(s.From); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte("From: " + s.From + "\r\nTo: " + to + "\r\nSubject: " + subject + "\r\n\r\n" + body + "\r\n")); err != nil {
		return err
	}
	return w.Close()
}

func badHeader(v string) bool {
	return strings.ContainsAny(v, "\r\n")
}

type Resend struct {
	APIKey string
	From   string
	Client *http.Client
}

func (r Resend) Send(ctx context.Context, to, subject, body string) error {
	if r.APIKey == "" || r.From == "" {
		return fmt.Errorf("resend is not configured")
	}
	payload, err := json.Marshal(map[string]any{
		"from":    r.From,
		"to":      []string{to},
		"subject": subject,
		"text":    body,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.resend.com/emails", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.APIKey)
	req.Header.Set("Content-Type", "application/json")
	client := r.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("resend %s", resp.Status)
	}
	return nil
}

func New(transport, host, port, user, pass, from, resendKey string) Sender {
	switch strings.ToLower(transport) {
	case "smtp":
		if port == "" {
			port = "587"
		}
		return SMTP{Host: host, Port: port, User: user, Pass: pass, From: from}
	case "resend":
		return Resend{APIKey: resendKey, From: from}
	default:
		return nil
	}
}
