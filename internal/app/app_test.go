package app

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/bootstrap"
	"github.com/maltzsama/baleia/internal/config"
)

func TestNew_RequiresService(t *testing.T) {
	t.Parallel()
	if _, err := New(context.Background(), &config.Config{}, Options{}); !errors.Is(err, ErrNoService) {
		t.Fatalf("err = %v, want ErrNoService", err)
	}
}

// TestNew_RequiresEncryptionKey: neither service starts without the key that
// encrypts credentials and results, and nothing is dialed first.
func TestNew_RequiresEncryptionKey(t *testing.T) {
	t.Parallel()
	for _, service := range []string{"api", "worker"} {
		_, err := New(context.Background(), &config.Config{}, Options{Service: service})
		if !errors.Is(err, bootstrap.ErrEncryptionKeyRequired) {
			t.Errorf("%s: New() = %v, want ErrEncryptionKeyRequired", service, err)
		}
	}
}

// TestClose_ReverseOrderOnce: the last built is released first, and a second
// Close does nothing.
func TestClose_ReverseOrderOnce(t *testing.T) {
	t.Parallel()
	var got []int
	c := &Core{}
	for i := range 3 {
		c.onClose(func() { got = append(got, i) })
	}
	c.Close()
	c.Close()
	if !slices.Equal(got, []int{2, 1, 0}) {
		t.Fatalf("close order = %v, want [2 1 0]", got)
	}
}

// TestLoadSQEScopeKeys: references are resolved, and a bad key stops the start,
// SQE being disabled, before anything is dialed.
//
//nolint:paralleltest // t.Setenv: the environment is process-wide.
func TestLoadSQEScopeKeys(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	text := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "scope.pem"), text, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BALEIA_TEST_EMPTY", "")

	cfg := &config.Config{SecretFileBaseDir: dir, SQEScopeKey: "@baleia-secret[file:scope.pem]", SQEScopeKeySecondary: "@baleia-secret[file:scope.pem]"}
	if keys, err := loadSQEScopeKeys(cfg); err != nil || len(keys.Public()) != 1 {
		t.Fatalf("references: %d keys, %v", len(keys.Public()), err)
	}
	cfg.SQEScopeKeySecondary = "@baleia-secret[env:BALEIA_TEST_EMPTY]"
	if _, err := loadSQEScopeKeys(cfg); err == nil || !strings.HasPrefix(err.Error(), "BALEIA_SQE_SCOPE_KEY_SECONDARY: ") {
		t.Fatalf("empty reference: err = %v", err)
	}
	_, err = New(context.Background(), &config.Config{SQEScopeKey: "not a key"}, Options{Service: "api"})
	if err == nil || !strings.HasPrefix(err.Error(), "BALEIA_SQE_SCOPE_KEY: ") {
		t.Fatalf("New() = %v, want an error naming BALEIA_SQE_SCOPE_KEY", err)
	}
}
