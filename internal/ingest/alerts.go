package ingest

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"borsax/internal/mail"
	"borsax/internal/market"
)

type alertMail struct {
	ID      int64
	To      string
	Subject string
	Body    string
	SentAt  time.Time
}

func (h *Hub) senderFor(ctx context.Context) mail.Sender {
	h.mu.RLock()
	fallback := h.sender
	st := h.store
	h.mu.RUnlock()
	if st == nil {
		return fallback
	}
	settings, ok, err := st.MailSettings(ctx)
	if err != nil {
		slog.Warn("mail settings", "err", err)
		return fallback
	}
	if !ok {
		return fallback
	}
	return mail.New(settings.Transport, settings.SMTPHost, settings.SMTPPort, settings.SMTPUser, settings.SMTPPassword, settings.MailFrom, settings.ResendKey)
}

func (h *Hub) SetSender(s mail.Sender) {
	h.mu.Lock()
	h.sender = s
	h.mu.Unlock()
}

func (h *Hub) ReplaceRules(rules []market.AlertRule) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rules = map[string][]*market.AlertRule{}
	for i := range rules {
		rule := rules[i]
		if !rule.Enabled {
			continue
		}
		cp := rule
		h.rules[cp.Key()] = append(h.rules[cp.Key()], &cp)
		if cp.ID > h.nextRule {
			h.nextRule = cp.ID
		}
	}
}

func (h *Hub) AddRule(ctx context.Context, rule market.AlertRule) (market.AlertRule, error) {
	ex, sym, err := ParseSymbol(rule.Symbol, h.cfg.Exchange)
	if err != nil {
		return market.AlertRule{}, err
	}
	rule.Exchange = ex
	rule.Symbol = sym
	if !validAlertKind(rule.Kind) {
		return market.AlertRule{}, errAlertKind
	}
	if rule.Email == "" || !strings.Contains(rule.Email, "@") {
		return market.AlertRule{}, errAlertEmail
	}
	if rule.Cooldown <= 0 {
		rule.Cooldown = int(h.cfg.AlertCooldown / time.Second)
		if rule.Cooldown <= 0 {
			rule.Cooldown = 900
		}
	}
	rule.Enabled = true
	if rule.ID == 0 && h.store != nil {
		wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		saved, err := h.store.InsertAlert(wctx, rule)
		cancel()
		if err != nil {
			return market.AlertRule{}, err
		}
		rule.ID = saved.ID
	}
	h.mu.Lock()
	if rule.ID == 0 {
		h.nextRule++
		rule.ID = h.nextRule
	} else if rule.ID > h.nextRule {
		h.nextRule = rule.ID
	}
	cp := rule
	h.rules[rule.Key()] = append(h.rules[rule.Key()], &cp)
	h.mu.Unlock()
	return rule, nil
}

func (h *Hub) DeleteRule(id int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, list := range h.rules {
		for i, rule := range list {
			if rule.ID == id {
				h.rules[key] = append(list[:i], list[i+1:]...)
				if len(h.rules[key]) == 0 {
					delete(h.rules, key)
				}
				return true
			}
		}
	}
	return false
}

func (h *Hub) Rules() []market.AlertRule {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := []market.AlertRule{}
	for _, list := range h.rules {
		for _, rule := range list {
			out = append(out, *rule)
		}
	}
	return out
}

func (h *Hub) evalAlertsLocked(q market.Quote) {
	now := q.UpdatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	for _, rule := range h.rules[q.ID()] {
		if !rule.Enabled || !ruleHit(*rule, q) {
			continue
		}
		cool := time.Duration(rule.Cooldown) * time.Second
		if cool <= 0 {
			cool = 15 * time.Minute
		}
		if !rule.LastSent.IsZero() && now.Sub(rule.LastSent) < cool {
			continue
		}
		job := alertMail{
			ID:      rule.ID,
			To:      rule.Email,
			Subject: q.Symbol + " " + rule.Kind,
			Body:    alertBody(q, *rule),
			SentAt:  now,
		}
		select {
		case h.mailq <- job:
			rule.LastSent = now
		default:
			slog.Warn("alert queue full", "symbol", q.Symbol, "kind", rule.Kind)
		}
	}
}

func (h *Hub) clearAlertSent(id int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, list := range h.rules {
		for _, rule := range list {
			if rule.ID == id {
				rule.LastSent = time.Time{}
				return
			}
		}
	}
}

func (h *Hub) alertLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-h.mailq:
			sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			sender := h.senderFor(sctx)
			var err error
			if sender == nil {
				err = errString("mail is off")
			} else {
				err = sender.Send(sctx, job.To, job.Subject, job.Body)
			}
			cancel()
			if err != nil {
				slog.Warn("alert send", "to", job.To, "err", err)
				h.clearAlertSent(job.ID)
				continue
			}
			if h.store != nil {
				wctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				err = h.store.MarkAlertSent(wctx, job.ID, job.SentAt)
				cancel()
				if err != nil {
					slog.Warn("alert last_sent", "id", job.ID, "err", err)
					h.clearAlertSent(job.ID)
				}
			}
		}
	}
}

func ruleHit(rule market.AlertRule, q market.Quote) bool {
	switch rule.Kind {
	case "price_above":
		v := first(q.Last, q.Close)
		return v != nil && *v > rule.Threshold
	case "price_below":
		v := first(q.Last, q.Close)
		return v != nil && *v < rule.Threshold
	case "pct_above":
		return q.PctChange != nil && *q.PctChange > rule.Threshold
	case "pct_below":
		return q.PctChange != nil && *q.PctChange < rule.Threshold
	case "volume_above":
		return q.Volume != nil && *q.Volume >= rule.Threshold
	default:
		return false
	}
}

func alertBody(q market.Quote, rule market.AlertRule) string {
	last := "n/a"
	if v := first(q.Last, q.Close); v != nil {
		last = strconv.FormatFloat(*v, 'f', -1, 64)
	}
	return q.Exchange + "~" + q.Symbol + " " + rule.Kind + " " + strconv.FormatFloat(rule.Threshold, 'f', -1, 64) + "\nlast " + last
}

func validAlertKind(kind string) bool {
	switch kind {
	case "price_above", "price_below", "pct_above", "pct_below", "volume_above":
		return true
	default:
		return false
	}
}

var (
	errAlertKind  = errString("unknown alert kind")
	errAlertEmail = errString("email is required")
)

func IsRuleInput(err error) bool {
	return errors.Is(err, ErrSymbol) || errors.Is(err, errAlertKind) || errors.Is(err, errAlertEmail)
}

type errString string

func (e errString) Error() string { return string(e) }
