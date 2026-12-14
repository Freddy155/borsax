package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"borsax/internal/api"
	"borsax/internal/config"
	"borsax/internal/ingest"
	"borsax/internal/mail"
	"borsax/internal/store"
)

func main() {
	cfg := config.Load()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		slog.Error("postgres", "err", err)
		os.Exit(1)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		slog.Error("migrate", "err", err)
		os.Exit(1)
	}
	if err := st.EnsureAdmin(ctx, cfg.AdminUser, cfg.AdminPassword); err != nil {
		slog.Error("admin", "err", err)
		os.Exit(1)
	}

	hub := ingest.New(cfg, st)
	hub.SetSender(mail.New(cfg.MailTransport, cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUser, cfg.SMTPPassword, cfg.MailFrom, cfg.ResendAPIKey))
	if err := hub.Load(ctx); err != nil {
		slog.Error("load", "err", err)
		os.Exit(1)
	}
	if rules, err := st.ListAlerts(ctx); err != nil {
		slog.Error("alerts", "err", err)
		os.Exit(1)
	} else {
		hub.ReplaceRules(rules)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		hub.Run(ctx)
	}()

	slog.Info("listening", "addr", cfg.HTTPAddr)
	err = api.New(cfg, hub, st).Listen(ctx)
	if ctx.Err() != nil {
		<-done
	}
	if err != nil {
		slog.Error("http", "err", err)
		os.Exit(1)
	}
}
