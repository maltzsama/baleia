package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/maltzsama/baleia/internal/app"
	bindtrino "github.com/maltzsama/baleia/internal/bindings/trino"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/metrics"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/sqescope"
	"github.com/maltzsama/baleia/internal/storage"
	"go.temporal.io/sdk/client"
	"gorm.io/gorm"
)

// getScopeKeys asks for the JWKS without credentials; the rest of the graph is empty.
func getScopeKeys(t *testing.T, keys *sqescope.Keys) *httptest.ResponseRecorder {
	t.Helper()
	s, err := New(t.Context(), &app.Core{
		Config: &config.Config{}, Logger: slog.New(slog.DiscardHandler), Metrics: metrics.New("api"),
		Store: &gorm.DB{}, Temporal: struct{ client.Client }{}, Storage: &storage.S3Client{},
		Connections: &connections.Registry{}, Engines: &queryengine.Manager{}, Dialects: dialect.NewRegistry(),
		Binder: &bindtrino.Binder{}, Dialer: &connections.Dialer{}, SQEScopeKeys: keys,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.rl.Stop()
	defer s.authLimiter.Stop()
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/sqe/scope/jwks.json", nil))
	return rec
}

func TestSQEScopeKeys(t *testing.T) {
	t.Parallel()
	// A key whose x or y starts with a zero byte (1 in 128), which an encoding
	// without padding would shorten.
	var key *ecdsa.PrivateKey
	for point := []byte(nil); point == nil || point[1] != 0 && point[33] != 0; {
		var err error
		if key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
			t.Fatal(err)
		}
		if point, err = key.PublicKey.Bytes(); err != nil {
			t.Fatal(err)
		}
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := sqescope.Load(string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})), "")
	if err != nil {
		t.Fatal(err)
	}

	rec := getScopeKeys(t, keys)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age=300" {
		t.Fatalf("status %d, Cache-Control %q: %s", rec.Code, rec.Header().Get("Cache-Control"), rec.Body)
	}
	var set struct{ Keys []map[string]string }
	if err := json.Unmarshal(rec.Body.Bytes(), &set); err != nil || len(set.Keys) != 1 {
		t.Fatalf("set = %s, %v", rec.Body, err)
	}
	jwk := set.Keys[0]
	// Exactly the public members: no "d", nothing SQE does not expect.
	if len(jwk) != 7 || jwk["kty"] != "EC" || jwk["crv"] != "P-256" || jwk["alg"] != "ES256" || jwk["use"] != "sig" {
		t.Fatalf("members = %v", jwk)
	}
	scalar, err := key.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec.Body.String(), base64.RawURLEncoding.EncodeToString(scalar)) {
		t.Fatal("the set holds private key material")
	}

	point := []byte{4}
	for _, member := range []string{"x", "y"} {
		b, err := base64.RawURLEncoding.DecodeString(jwk[member])
		if err != nil || len(b) != 32 {
			t.Fatalf("%s is %d bytes, %v; want 32", member, len(b), err)
		}
		point = append(point, b...)
	}
	public, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
	if err != nil {
		t.Fatal(err)
	}
	// As SQE does. sqescope's tests check the kid against RFC 7638.
	kid, signer := keys.SigningKey()
	token, err := jwt.New(jwt.SigningMethodES256).SignedString(signer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jwt.Parse(token, func(*jwt.Token) (any, error) { return public, nil }, jwt.WithValidMethods([]string{"ES256"})); err != nil || jwk["kid"] != kid {
		t.Fatalf("published kid %q does not verify what %q signed: %v", jwk["kid"], kid, err)
	}

	if rec := getScopeKeys(t, nil); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"code":"not_found"`) {
		t.Fatalf("without a key: status %d: %s", rec.Code, rec.Body)
	}
}
