package ui

import (
	"errors"
	"net/http"
	"testing"

	"github.com/maltzsama/baleia/internal/trino"
)

func TestClient_NotConfigured(t *testing.T) {
	t.Parallel()
	_, err := New("", "baleia_admin", "", http.DefaultClient).Stats(t.Context())
	if !errors.Is(err, trino.ErrNotConfigured) {
		t.Fatalf("error = %v, want ErrNotConfigured", err)
	}
}
