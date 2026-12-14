package config

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	DatabaseURL     string
	HTTPAddr        string
	AdminUser       string
	AdminPassword   string
	Username        string
	Password        string
	PricePassword   string
	Exchange        string
	Pins            []string
	MaxDetail       int
	TradeRetention  time.Duration
	MinuteRetention time.Duration
	QuoteFlush      time.Duration
	StaleAfter      time.Duration
	IndexSymbols    []string
	MailTransport   string
	SMTPHost        string
	SMTPPort        string
	SMTPUser        string
	SMTPPassword    string
	MailFrom        string
	ResendAPIKey    string
	AlertCooldown   time.Duration
}

func Load() Config {
	cfg := Config{
		DatabaseURL:     getenv("DATABASE_URL", "postgres://borsax:borsax@127.0.0.1:5432/borsax?sslmode=disable"),
		HTTPAddr:        getenv("HTTP_ADDR", "127.0.0.1:8080"),
		AdminUser:       os.Getenv("ADMIN_USER"),
		AdminPassword:   os.Getenv("ADMIN_PASSWORD"),
		Username:        os.Getenv("MUBASHER_USERNAME"),
		Password:        os.Getenv("MUBASHER_PASSWORD"),
		PricePassword:   getenv("MUBASHER_PRICE_PASSWORD", "******"),
		Exchange:        getenv("EXCHANGE", "CASE"),
		MaxDetail:       getenvInt("MAX_DETAIL", 20),
		TradeRetention:  days(getenvInt("TRADE_RETENTION_DAYS", 7)),
		MinuteRetention: days(getenvInt("BAR_1M_RETENTION_DAYS", 30)),
		QuoteFlush:      2 * time.Second,
		StaleAfter:      time.Duration(getenvInt("STALE_AFTER", 30)) * time.Second,
		MailTransport:   strings.ToLower(getenv("MAIL_TRANSPORT", "off")),
		SMTPHost:        os.Getenv("SMTP_HOST"),
		SMTPPort:        getenv("SMTP_PORT", "587"),
		SMTPUser:        os.Getenv("SMTP_USER"),
		SMTPPassword:    os.Getenv("SMTP_PASSWORD"),
		MailFrom:        os.Getenv("MAIL_FROM"),
		ResendAPIKey:    os.Getenv("RESEND_API_KEY"),
		AlertCooldown:   time.Duration(getenvInt("ALERT_COOLDOWN", 900)) * time.Second,
	}
	cfg.IndexSymbols = splitList(getenv("INDEX_SYMBOLS", "EGX30,EGX33,EGX70,EGX100"))
	if cfg.Username == "" || cfg.Password == "" {
		if u, p, ok := fileCreds(getenv("MUBASHER_CREDENTIALS", "data/credentials.json")); ok {
			if cfg.Username == "" {
				cfg.Username = u
			}
			if cfg.Password == "" {
				cfg.Password = p
			}
		}
	}
	cfg.Pins = splitList(os.Getenv("BORSAX_PINS"))
	return cfg
}

func splitList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getenvInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func days(n int) time.Duration {
	if n <= 0 {
		return 0
	}
	return time.Duration(n) * 24 * time.Hour
}

func fileCreds(path string) (string, string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", false
	}
	var doc struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if json.Unmarshal(b, &doc) != nil || doc.Username == "" || doc.Password == "" {
		return "", "", false
	}
	return doc.Username, doc.Password, true
}
