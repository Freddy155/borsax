package store

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestKeyLive(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	if !keyLive(nil, now) {
		t.Fatal("nil expiry should stay live")
	}
	future := now.Add(time.Minute)
	if !keyLive(&future, now) {
		t.Fatal("future expiry should stay live")
	}
	past := now.Add(-time.Second)
	if keyLive(&past, now) || keyLive(&now, now) {
		t.Fatal("past or exact expiry should be dead")
	}
}

func TestDummyPasswordHashIsRealBcrypt(t *testing.T) {
	cost, err := bcrypt.Cost([]byte(dummyPasswordHash))
	if err != nil || cost != bcrypt.DefaultCost {
		t.Fatalf("cost %d err %v", cost, err)
	}
	if CheckPassword(dummyPasswordHash, "wrong") {
		t.Fatal("dummy hash matched")
	}
}

func TestLoginAndKeyExpiry(t *testing.T) {
	url := os.Getenv("BORSAX_TEST_DATABASE")
	if url == "" {
		t.Skip("set BORSAX_TEST_DATABASE to run")
	}
	ctx := context.Background()
	st, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const user = "borsax-auth-test"
	const pass = "correct-pass"
	hash, err := HashPassword(pass)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.pool.Exec(ctx, `DELETE FROM admin WHERE username=$1`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := st.pool.Exec(ctx, `INSERT INTO admin (username, password_hash) VALUES ($1,$2)`, user, hash); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = st.pool.Exec(context.Background(), `DELETE FROM api_keys WHERE name IN ('audit-live','audit-dead')`)
		_, _ = st.pool.Exec(context.Background(), `DELETE FROM admin WHERE username=$1`, user)
	})

	if _, err := st.Login(ctx, user, "wrong-pass"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bad password: %v", err)
	}
	session, err := st.Login(ctx, user, pass)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = st.pool.Exec(context.Background(), `DELETE FROM admin_sessions WHERE token_hash=$1`, HashToken(session.Secret))
	})
	admin, _, err := st.AuthSecret(ctx, session.Secret)
	if err != nil || !admin {
		t.Fatalf("session admin=%v err=%v", admin, err)
	}

	past := time.Now().Add(-time.Minute)
	dead, err := st.CreateKey(ctx, "audit-dead", &past)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AuthSecret(ctx, dead.Secret); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired key: %v", err)
	}
	future := time.Now().Add(time.Hour)
	live, err := st.CreateKey(ctx, "audit-live", &future)
	if err != nil {
		t.Fatal(err)
	}
	isAdmin, id, err := st.AuthSecret(ctx, live.Secret)
	if err != nil || isAdmin || id == 0 {
		t.Fatalf("live key admin=%v id=%d err=%v", isAdmin, id, err)
	}
}
