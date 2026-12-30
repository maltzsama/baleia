package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/app"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/testdb"
)

// TestSQEIsOfferedByItsSetting (#1448): the API and the worker have the SQE
// connection type and engine with BALEIA_SQE_ENABLED, and neither without it.
//
//nolint:paralleltest // t.Setenv: the environment is process-wide.
func TestSQEIsOfferedByItsSetting(t *testing.T) {
	dsn, temporal := testdb.DSN(t), temporalStub(t)
	for _, offered := range []bool{false, true} {
		t.Run(strconv.FormatBool(offered), func(t *testing.T) {
			key := ""
			if offered {
				key = scopeKey(t)
			}
			for name, value := range map[string]string{
				"BALEIA_SQE_ENABLED": strconv.FormatBool(offered), "BALEIA_SQE_SCOPE_KEY": key,
				"BALEIA_SQE_SCOPE_KEY_SECONDARY": "", "TRINO_URL": "", "DATABASE_URL": dsn,
				"TEMPORAL_HOST": temporal, "JWT_SECRET": strings.Repeat("s", config.MinJWTSecretLen),
				"BALEIA_DB_MAX_CONNS": "4", "BALEIA_REDIS_URL": "", "BALEIA_ENCRYPTION_KEY": strings.Repeat("e", config.MinEncryptionKeyLen),
				"BALEIA_TRINO_PASSWORD": "", "BALEIA_TRINO_CA_FILE": "", "BALEIA_DATA_POLICIES": "",
				"BALEIA_BI_GATEWAY_ADDR": "", "BALEIA_TRACING_ENABLED": "", "BALEIA_DEFAULT_ENGINE_ID": "",
			} {
				t.Setenv(name, value)
			}
			cfg := config.Load()
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			for _, service := range []string{"api", "worker"} {
				core, err := app.New(t.Context(), cfg, app.Options{Service: service, PoolSize: 4, Logger: slog.New(slog.DiscardHandler)})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(core.Close)
				if got := core.Engines.HasKind("sqe"); got != offered {
					t.Errorf("%s: sqe engine = %v, want %v", service, got, offered)
				}
				provider, err := core.Connections.Get(connections.KindSQE)
				if got := err == nil; got != offered {
					t.Errorf("%s: sqe connection type = %v (%v), want %v", service, got, err, offered)
				}
				if offered && err == nil && provider.Status().State != connections.StateExperimental {
					t.Errorf("%s: sqe is %q, want experimental", service, provider.Status().State)
				}
			}
		})
	}
}

// scopeKey is a new P-256 key in PEM, as BALEIA_SQE_SCOPE_KEY takes it.
func scopeKey(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
}
