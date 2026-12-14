package mubasher

import (
	"path/filepath"
	"testing"
)

func TestRememberCertRejectsAChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "borsax", "broker.sha256")
	if err := rememberCert(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := rememberCert(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := rememberCert(path, []byte("second")); err == nil {
		t.Fatal("accepted a new certificate")
	}
}
