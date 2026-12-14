package store

import (
	"context"
	"time"

	"borsax/internal/market"
)

func (s *Store) InsertAlert(ctx context.Context, rule market.AlertRule) (market.AlertRule, error) {
	err := s.pool.QueryRow(ctx, `
		INSERT INTO alert_rules (exchange, symbol, kind, threshold, email, cooldown_seconds, enabled)
		VALUES ($1,$2,$3,$4,$5,$6,TRUE)
		RETURNING id`,
		rule.Exchange, rule.Symbol, rule.Kind, rule.Threshold, rule.Email, rule.Cooldown,
	).Scan(&rule.ID)
	return rule, err
}

func (s *Store) ListAlerts(ctx context.Context) ([]market.AlertRule, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, exchange, symbol, kind, threshold, email, cooldown_seconds, last_sent, enabled
		FROM alert_rules WHERE enabled ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []market.AlertRule
	for rows.Next() {
		var rule market.AlertRule
		var last *time.Time
		if err := rows.Scan(&rule.ID, &rule.Exchange, &rule.Symbol, &rule.Kind, &rule.Threshold, &rule.Email, &rule.Cooldown, &last, &rule.Enabled); err != nil {
			return nil, err
		}
		if last != nil {
			rule.LastSent = *last
		}
		out = append(out, rule)
	}
	return out, rows.Err()
}

func (s *Store) DeleteAlert(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `UPDATE alert_rules SET enabled = FALSE WHERE id = $1 AND enabled`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) MarkAlertSent(ctx context.Context, id int64, at time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE alert_rules SET last_sent = $2 WHERE id = $1`, id, at)
	return err
}
