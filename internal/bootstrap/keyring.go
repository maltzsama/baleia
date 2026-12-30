package bootstrap

import (
	"errors"
	"fmt"

	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/crypto"
)

// ErrEncryptionKeyRequired is returned when no BALEIA_ENCRYPTION_KEY is
// configured: stored credentials and query results are encrypted under it, so
// neither the API nor the worker runs without one.
var ErrEncryptionKeyRequired = errors.New("BALEIA_ENCRYPTION_KEY is required (stored credentials and query results are encrypted with it): generate one with `openssl rand -hex 32` and give the API and the worker the same value")

// LoadKeyring builds the credential keyring from configuration.
func LoadKeyring(cfg *config.Config) (*crypto.Keyring, error) {
	if cfg.EncryptionKey == "" {
		return nil, ErrEncryptionKeyRequired
	}
	return crypto.NewKeyring(cfg.EncryptionKey, cfg.EncryptionKeyPrevious)
}

// LoadResultKeyring builds the keyring of stored query results from the same
// keys, in a derivation domain of its own.
func LoadResultKeyring(cfg *config.Config) (*crypto.Keyring, error) {
	if cfg.EncryptionKey == "" {
		return nil, ErrEncryptionKeyRequired
	}
	return crypto.NewResultKeyring(cfg.EncryptionKey, cfg.EncryptionKeyPrevious)
}

// LoadRegistryKeyring builds the catalog-registry keyring from configuration
// (Phase B of #31 / D4). An absent key returns a nil keyring and keeps Phase B
// disabled: registry rows stay plaintext.
func LoadRegistryKeyring(cfg *config.Config) (*crypto.Keyring, error) {
	if cfg.RegistryKey == "" {
		return nil, nil
	}
	kr, err := crypto.NewRegistryKeyring(cfg.RegistryKey, cfg.RegistryKeyPrevious)
	if err != nil {
		return nil, fmt.Errorf("registry key: %w", err)
	}
	return kr, nil
}
