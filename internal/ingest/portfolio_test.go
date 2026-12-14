package ingest

import (
	"context"
	"errors"
	"testing"

	"borsax/internal/config"
)

func TestImportWithoutPriceSession(t *testing.T) {
	h := New(config.Config{}, nil)
	err := h.ImportPortfolios(context.Background())
	if !errors.Is(err, ErrPriceDown) {
		t.Fatalf("err %v", err)
	}
}
