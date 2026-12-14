package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

const adminSessionTTL = 7 * 24 * time.Hour

// Same cost as HashPassword, so a missing username is not faster than a wrong password.
const dummyPasswordHash = "$2a$10$uPl8rZPSpmqjK/lkZ21tKeO.O96DTXSex54EPVtLlimT8kjsXGQ3K"

type Token struct {
	ID        int64
	Name      string
	Secret    string
	CreatedAt time.Time
	ExpiresAt *time.Time
	LastUsed  *time.Time
	Requests  int64
	Messages  int64
	BytesIn   int64
	BytesOut  int64
	Daily     []DayUsage
}

type DayUsage struct {
	Day      time.Time `json:"day"`
	Requests int64     `json:"request_count"`
	Messages int64     `json:"ws_messages"`
	BytesIn  int64     `json:"bytes_in"`
	BytesOut int64     `json:"bytes_out"`
}

type MailSettings struct {
	Transport    string
	SMTPHost     string
	SMTPPort     string
	SMTPUser     string
	SMTPPassword string
	MailFrom     string
	ResendKey    string
}

type Watchlist struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Symbols   []string  `json:"symbols"`
	CreatedAt time.Time `json:"created_at"`
}

func HashPassword(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(b), err
}

func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func NewToken() (string, string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	secret := hex.EncodeToString(buf)
	return secret, HashToken(secret), nil
}

func HashToken(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func keyLive(expires *time.Time, now time.Time) bool {
	return expires == nil || expires.After(now)
}

func (s *Store) EnsureAdmin(ctx context.Context, username, password string) error {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM admin`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	username = strings.TrimSpace(username)
	if username == "" || utf8.RuneCountInString(password) < 8 {
		return fmt.Errorf("set ADMIN_USER and ADMIN_PASSWORD (8 or more characters) before the first start")
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO admin (username, password_hash) VALUES ($1,$2)`, username, hash)
	if isUnique(err) {
		return nil
	}
	return err
}

func (s *Store) Login(ctx context.Context, username, password string) (Token, error) {
	var hash string
	err := s.pool.QueryRow(ctx, `SELECT password_hash FROM admin WHERE username=$1`, strings.TrimSpace(username)).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		CheckPassword(dummyPasswordHash, password)
		return Token{}, ErrNotFound
	}
	if err != nil {
		return Token{}, err
	}
	if !CheckPassword(hash, password) {
		return Token{}, ErrNotFound
	}
	secret, tokenHash, err := NewToken()
	if err != nil {
		return Token{}, err
	}
	_, _ = s.pool.Exec(ctx, `DELETE FROM admin_sessions WHERE expires_at <= now()`)
	var token Token
	token.Secret = secret
	expires := time.Now().Add(adminSessionTTL)
	token.ExpiresAt = &expires
	err = s.pool.QueryRow(ctx, `INSERT INTO admin_sessions (token_hash, expires_at) VALUES ($1,$2) RETURNING id, created_at`, tokenHash, expires).Scan(&token.ID, &token.CreatedAt)
	return token, err
}

func (s *Store) AdminName(ctx context.Context) (string, error) {
	var name string
	err := s.pool.QueryRow(ctx, `SELECT username FROM admin ORDER BY id LIMIT 1`).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return name, err
}

// AuthSecret reports an admin session or a live API key. Expired keys are not found.
func (s *Store) AuthSecret(ctx context.Context, secret string) (admin bool, keyID int64, err error) {
	hash := HashToken(secret)
	var sid int64
	err = s.pool.QueryRow(ctx, `SELECT id FROM admin_sessions WHERE token_hash=$1 AND expires_at > now()`, hash).Scan(&sid)
	if err == nil {
		return true, 0, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, 0, err
	}
	var exp *time.Time
	err = s.pool.QueryRow(ctx, `SELECT id, expires_at FROM api_keys WHERE token_hash=$1`, hash).Scan(&keyID, &exp)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, 0, ErrNotFound
	}
	if err != nil {
		return false, 0, err
	}
	if !keyLive(exp, time.Now()) {
		return false, 0, ErrNotFound
	}
	return false, keyID, nil
}

func (s *Store) CreateKey(ctx context.Context, name string, expires *time.Time) (Token, error) {
	secret, tokenHash, err := NewToken()
	if err != nil {
		return Token{}, err
	}
	var token Token
	token.Name = name
	token.Secret = secret
	token.ExpiresAt = expires
	err = s.pool.QueryRow(ctx, `INSERT INTO api_keys (name, token_hash, expires_at) VALUES ($1,$2,$3) RETURNING id, created_at`, name, tokenHash, expires).Scan(&token.ID, &token.CreatedAt)
	return token, err
}

func (s *Store) ListKeys(ctx context.Context) ([]Token, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, created_at, expires_at, last_used_at, request_count, ws_messages, bytes_in, bytes_out
		FROM api_keys ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Token
	for rows.Next() {
		token, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, token)
	}
	return out, rows.Err()
}

func (s *Store) Key(ctx context.Context, id int64) (Token, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, created_at, expires_at, last_used_at, request_count, ws_messages, bytes_in, bytes_out
		FROM api_keys WHERE id=$1`, id)
	if err != nil {
		return Token{}, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Token{}, err
		}
		return Token{}, ErrNotFound
	}
	token, err := scanKey(rows)
	if err != nil {
		return Token{}, err
	}
	days, err := s.pool.Query(ctx, `
		SELECT day, request_count, ws_messages, bytes_in, bytes_out
		FROM api_key_daily WHERE api_key_id=$1 ORDER BY day`, id)
	if err != nil {
		return Token{}, err
	}
	defer days.Close()
	for days.Next() {
		var day DayUsage
		if err := days.Scan(&day.Day, &day.Requests, &day.Messages, &day.BytesIn, &day.BytesOut); err != nil {
			return Token{}, err
		}
		token.Daily = append(token.Daily, day)
	}
	if token.Daily == nil {
		token.Daily = []DayUsage{}
	}
	return token, days.Err()
}

func (s *Store) SetKeyExpiry(ctx context.Context, id int64, expires *time.Time) error {
	tag, err := s.pool.Exec(ctx, `UPDATE api_keys SET expires_at=$2 WHERE id=$1`, id, expires)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteKey(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM api_keys WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) AddUsage(ctx context.Context, id, requests, messages, in, out int64) error {
	if requests == 0 && messages == 0 && in == 0 && out == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `
		UPDATE api_keys SET last_used_at=now(),
			request_count=request_count+$2, ws_messages=ws_messages+$3,
			bytes_in=bytes_in+$4, bytes_out=bytes_out+$5
		WHERE id=$1`, id, requests, messages, in, out)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO api_key_daily (api_key_id, day, request_count, ws_messages, bytes_in, bytes_out)
		VALUES ($1, (now() AT TIME ZONE 'Africa/Cairo')::date, $2, $3, $4, $5)
		ON CONFLICT (api_key_id, day) DO UPDATE SET
			request_count=api_key_daily.request_count+EXCLUDED.request_count,
			ws_messages=api_key_daily.ws_messages+EXCLUDED.ws_messages,
			bytes_in=api_key_daily.bytes_in+EXCLUDED.bytes_in,
			bytes_out=api_key_daily.bytes_out+EXCLUDED.bytes_out`,
		id, requests, messages, in, out)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type keyRow interface {
	Scan(dest ...any) error
}

func scanKey(row keyRow) (Token, error) {
	var token Token
	err := row.Scan(&token.ID, &token.Name, &token.CreatedAt, &token.ExpiresAt, &token.LastUsed, &token.Requests, &token.Messages, &token.BytesIn, &token.BytesOut)
	return token, err
}

func (s *Store) MailSettings(ctx context.Context) (MailSettings, bool, error) {
	var m MailSettings
	err := s.pool.QueryRow(ctx, `
		SELECT transport, smtp_host, smtp_port, smtp_user, smtp_password, mail_from, resend_api_key
		FROM mail_settings WHERE id=1`).Scan(
		&m.Transport, &m.SMTPHost, &m.SMTPPort, &m.SMTPUser, &m.SMTPPassword, &m.MailFrom, &m.ResendKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return MailSettings{}, false, nil
	}
	return m, err == nil, err
}

func (s *Store) SaveMailSettings(ctx context.Context, m MailSettings) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mail_settings (id, transport, smtp_host, smtp_port, smtp_user, smtp_password, mail_from, resend_api_key)
		VALUES (1,$1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (id) DO UPDATE SET
			transport=EXCLUDED.transport, smtp_host=EXCLUDED.smtp_host, smtp_port=EXCLUDED.smtp_port,
			smtp_user=EXCLUDED.smtp_user, smtp_password=EXCLUDED.smtp_password,
			mail_from=EXCLUDED.mail_from, resend_api_key=EXCLUDED.resend_api_key`,
		m.Transport, m.SMTPHost, m.SMTPPort, m.SMTPUser, m.SMTPPassword, m.MailFrom, m.ResendKey)
	return err
}

func (s *Store) ListWatchlists(ctx context.Context) ([]Watchlist, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, created_at FROM watchlists ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Watchlist
	for rows.Next() {
		var list Watchlist
		if err := rows.Scan(&list.ID, &list.Name, &list.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, list)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		symbols, err := s.watchSymbols(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Symbols = symbols
	}
	return out, nil
}

func (s *Store) Watchlist(ctx context.Context, id int64) (Watchlist, error) {
	var list Watchlist
	err := s.pool.QueryRow(ctx, `SELECT id, name, created_at FROM watchlists WHERE id=$1`, id).Scan(&list.ID, &list.Name, &list.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Watchlist{}, ErrNotFound
	}
	if err != nil {
		return Watchlist{}, err
	}
	list.Symbols, err = s.watchSymbols(ctx, list.ID)
	return list, err
}

func (s *Store) SaveWatchlist(ctx context.Context, id int64, name string, rows [][2]string) (Watchlist, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Watchlist{}, err
	}
	defer tx.Rollback(ctx)
	list := Watchlist{ID: id, Name: name, Symbols: make([]string, 0, len(rows))}
	if id == 0 {
		err = tx.QueryRow(ctx, `INSERT INTO watchlists (name) VALUES ($1) RETURNING id, created_at`, name).Scan(&list.ID, &list.CreatedAt)
	} else {
		err = tx.QueryRow(ctx, `UPDATE watchlists SET name=$2 WHERE id=$1 RETURNING created_at`, id, name).Scan(&list.CreatedAt)
	}
	if isUnique(err) {
		return Watchlist{}, ErrConflict
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Watchlist{}, ErrNotFound
	}
	if err != nil {
		return Watchlist{}, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM watchlist_symbols WHERE watchlist_id=$1`, list.ID); err != nil {
		return Watchlist{}, err
	}
	for i, row := range rows {
		if _, err := tx.Exec(ctx, `INSERT INTO watchlist_symbols (watchlist_id, exchange, symbol, position) VALUES ($1,$2,$3,$4)`, list.ID, row[0], row[1], i); err != nil {
			return Watchlist{}, err
		}
		list.Symbols = append(list.Symbols, row[1])
	}
	if err := tx.Commit(ctx); err != nil {
		return Watchlist{}, err
	}
	return list, nil
}

func (s *Store) DeleteWatchlist(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM watchlists WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) watchSymbols(ctx context.Context, id int64) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT symbol FROM watchlist_symbols WHERE watchlist_id=$1 ORDER BY position, symbol`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var sym string
		if err := rows.Scan(&sym); err != nil {
			return nil, err
		}
		out = append(out, sym)
	}
	if out == nil {
		out = []string{}
	}
	return out, rows.Err()
}

func isUnique(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
