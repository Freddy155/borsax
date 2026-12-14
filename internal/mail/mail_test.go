package mail

import (
	"context"
	"strings"
	"testing"
)

func TestSMTPRejectsHeaderInjection(t *testing.T) {
	err := (SMTP{Host: "127.0.0.1", Port: "1", From: "a@b.c"}).Send(context.Background(), "a@b.c\r\nBcc: x@y.z", "hi", "body")
	if err == nil || !strings.Contains(err.Error(), "invalid mail header") {
		t.Fatal(err)
	}
}
