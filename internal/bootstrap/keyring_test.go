package bootstrap

import (
	"errors"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/config"
)

const testKey = "k-0123456789abcdef0123456789abcdef"

// TestLoadKeyrings: there is no start without an encryption key, and the error
// says how to make one.
func TestLoadKeyrings(t *testing.T) {
	t.Parallel()

	creds, err := LoadKeyring(&config.Config{EncryptionKey: testKey})
	if err != nil || creds == nil {
		t.Fatalf("LoadKeyring = %v, %v", creds, err)
	}
	results, err := LoadResultKeyring(&config.Config{EncryptionKey: testKey})
	if err != nil || results == nil {
		t.Fatalf("LoadResultKeyring = %v, %v", results, err)
	}
	env, err := creds.Seal([]byte("secret"), "aad")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := results.Open(env, "aad"); err == nil {
		t.Error("the result keyring opened a credential")
	}

	if _, err := LoadKeyring(&config.Config{}); !errors.Is(err, ErrEncryptionKeyRequired) {
		t.Errorf("LoadKeyring without a key = %v", err)
	}
	if _, err := LoadResultKeyring(&config.Config{}); !errors.Is(err, ErrEncryptionKeyRequired) {
		t.Errorf("LoadResultKeyring without a key = %v", err)
	}
	if !strings.Contains(ErrEncryptionKeyRequired.Error(), "openssl rand -hex 32") {
		t.Error("the error does not say how to generate a key")
	}
	if _, err := LoadKeyring(&config.Config{EncryptionKey: "short"}); err == nil {
		t.Error("LoadKeyring accepted a short key")
	}
	if _, err := LoadResultKeyring(&config.Config{EncryptionKey: "short"}); err == nil {
		t.Error("LoadResultKeyring accepted a short key")
	}
}
