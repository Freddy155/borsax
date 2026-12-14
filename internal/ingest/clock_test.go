package ingest

import (
	"testing"
	"time"
)

func TestSessionAndStale(t *testing.T) {
	loc, err := time.LoadLocation("Africa/Cairo")
	if err != nil {
		t.Fatal(err)
	}
	sunday := time.Date(2026, 1, 4, 11, 0, 0, 0, loc) // Sunday
	if !InSession(sunday, loc) {
		t.Fatal("sunday 11:00 should be in session")
	}
	if !feedStale(false, time.Time{}, sunday, 30*time.Second, loc) {
		t.Fatal("down feed inside the session is stale")
	}
	if feedStale(true, sunday.Add(-10*time.Second), sunday, 30*time.Second, loc) {
		t.Fatal("fresh quote is not stale")
	}
	if !feedStale(true, sunday.Add(-time.Minute), sunday, 30*time.Second, loc) {
		t.Fatal("old quote inside the session is stale")
	}
	friday := time.Date(2026, 1, 2, 11, 0, 0, 0, loc)
	if InSession(friday, loc) || feedStale(false, time.Time{}, friday, 30*time.Second, loc) {
		t.Fatal("friday is outside the session")
	}
	closed := time.Date(2026, 1, 4, 15, 0, 0, 0, loc)
	if InSession(closed, loc) {
		t.Fatal("15:00 is after the close")
	}
}
