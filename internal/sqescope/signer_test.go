package sqescope

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/execscope"
)

func testSigner(t *testing.T, issuer string) *Signer {
	t.Helper()
	ec := pemOf("EC PRIVATE KEY")
	key := func() string { return ec(x509.MarshalECPrivateKey(newKey(t, elliptic.P256()))) }
	keys, errKeys := Load(key(), key())
	signer, errSigner := NewSigner(keys, issuer)
	if err := errors.Join(errKeys, errSigner); err != nil {
		t.Fatal(err)
	}
	return signer
}

func userToken(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("any key"))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// segment decodes one part of a compact JWS as plain JSON.
func segment(t *testing.T, token string, i int) (out map[string]any) {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(strings.Split(token, ".")[i])
	if err := errors.Join(err, json.Unmarshal(raw, &out)); err != nil {
		t.Fatal(err)
	}
	return out
}

// verify checks a scope as SQE does: against the published key its kid names.
func verify(keys *Keys, scope string) error {
	_, err := jwt.Parse(scope, func(token *jwt.Token) (any, error) {
		i := slices.IndexFunc(keys.Public(), func(k JWK) bool { return k.Kid == token.Header["kid"] })
		if i < 0 {
			return nil, errors.New("unknown kid")
		}
		x, errX := base64.RawURLEncoding.DecodeString(keys.Public()[i].X)
		y, errY := base64.RawURLEncoding.DecodeString(keys.Public()[i].Y)
		if err := errors.Join(errX, errY); err != nil {
			return nil, err
		}
		return ecdsa.ParseUncompressedPublicKey(elliptic.P256(), slices.Concat([]byte{4}, x, y))
	}, jwt.WithValidMethods([]string{"ES256"}), jwt.WithExpirationRequired())
	return err
}

func TestSigner_Sign(t *testing.T) {
	t.Parallel()
	user := userToken(t, jwt.MapClaims{"sub": "user-1", "jti": "token-1", "azp": "not copied", "exp": 1})
	for _, tc := range []struct {
		name     string
		catalogs []string
		readOnly bool
		want     map[string]any
	}{
		{"read write", []string{"sales", "ops"}, false, map[string]any{"sales": "read_write", "ops": "read_write"}},
		{"read only", []string{"sales", "ops"}, true, map[string]any{"sales": "read_only", "ops": "read_only"}},
		{"no catalogs", nil, false, map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				signer := testSigner(t, "https://baleia.example.test//")
				scope, err := signer.Sign(user, tc.catalogs, tc.readOnly)
				if err != nil {
					t.Fatal(err)
				}
				header := map[string]any{"alg": "ES256", "typ": "sqe-catalog-scope+jwt", "kid": signer.keys.Public()[0].Kid}
				if got := segment(t, scope, 0); !reflect.DeepEqual(got, header) {
					t.Errorf("header = %v, want %v", got, header)
				}
				now := float64(time.Now().Unix())
				claims := map[string]any{
					"iss": "https://baleia.example.test", "sub": "user-1", "jti": "token-1",
					"iat": now, "exp": now + 120, "catalogs": tc.want,
				}
				if got := segment(t, scope, 1); !reflect.DeepEqual(got, claims) {
					t.Errorf("claims = %v, want %v", got, claims)
				}
			})
		})
	}
}

func TestSigner_Sign_verifiesUntilItExpires(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		signer := testSigner(t, "https://baleia.example.test")
		scope, err := signer.Sign(userToken(t, jwt.MapClaims{"sub": "user-1", "jti": "token-1"}), []string{"sales"}, false)
		if err != nil {
			t.Fatal(err)
		}
		parts := strings.Split(scope, ".")
		parts[1] = base64.RawURLEncoding.EncodeToString([]byte(`{"catalogs":{"payroll":"read_write"}}`))
		if err := verify(signer.keys, strings.Join(parts, ".")); !errors.Is(err, jwt.ErrTokenSignatureInvalid) {
			t.Errorf("changed payload: %v", err)
		}
		time.Sleep(2*time.Minute - time.Second)
		if err := verify(signer.keys, scope); err != nil {
			t.Errorf("before two minutes: %v", err)
		}
		time.Sleep(time.Second)
		if err := verify(signer.keys, scope); !errors.Is(err, jwt.ErrTokenExpired) {
			t.Errorf("after two minutes: %v", err)
		}
	})
}

func TestSigner_Sign_refuses(t *testing.T) {
	t.Parallel()
	signer := testSigner(t, "https://baleia.example.test")
	with := func(claims jwt.MapClaims) string { return userToken(t, claims) }
	good := with(jwt.MapClaims{"sub": "secret-user", "jti": "secret-id"})
	header, _, _ := strings.Cut(good, ".")
	for _, tc := range []struct {
		name, token string
		catalogs    []string
	}{
		{name: "opaque token", token: "secret-opaque-token"},
		{name: "not base64", token: header + ".%secret-payload%.secret-signature"},
		{name: "not JSON", token: header + "." + base64.RawURLEncoding.EncodeToString([]byte("secret-text")) + ".secret-signature"},
		{name: "null payload", token: header + ".bnVsbA.secret-signature"},
		{name: "no sub", token: with(jwt.MapClaims{"jti": "secret-id"})},
		{name: "no jti", token: with(jwt.MapClaims{"sub": "secret-user"})},
		{name: "empty sub", token: with(jwt.MapClaims{"sub": "", "jti": "secret-id"})},
		{name: "empty jti", token: with(jwt.MapClaims{"sub": "secret-user", "jti": ""})},
		{name: "number as sub", token: with(jwt.MapClaims{"sub": 7, "jti": "secret-id"})},
		{name: "list as jti", token: with(jwt.MapClaims{"sub": "secret-user", "jti": []string{"secret-id"}})},
		{name: "Sub", token: with(jwt.MapClaims{"Sub": "secret-user", "jti": "secret-id"})},
		{name: "JTI", token: with(jwt.MapClaims{"sub": "secret-user", "JTI": "secret-id"})},
		{name: "blank catalog", token: good, catalogs: []string{"sales", " "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scope, err := signer.Sign(tc.token, tc.catalogs, false)
			if err == nil || scope != "" {
				t.Fatalf("Sign = %q, %v; want a refusal", scope, err)
			}
			if errors.Is(err, ErrUserToken) != (tc.catalogs == nil) {
				t.Errorf("errors.Is(%v, ErrUserToken) = %v", err, errors.Is(err, ErrUserToken))
			}
			for _, part := range append(strings.Split(tc.token, "."), "secret") {
				if part != "" && strings.Contains(err.Error(), part) {
					t.Errorf("the error repeats the token: %v", err)
				}
			}
		})
	}
}

func TestNewSigner_refuses(t *testing.T) {
	t.Parallel()
	keys := testSigner(t, "https://baleia.example.test").keys
	_, noKeys := NewSigner(nil, "https://baleia.example.test")
	_, noIssuer := NewSigner(keys, "")
	_, onlySlashes := NewSigner(keys, "//")
	if noKeys == nil || noIssuer == nil || onlySlashes == nil {
		t.Errorf("nil keys: %v; empty issuer: %v; only slashes: %v", noKeys, noIssuer, onlySlashes)
	}
}

type targets []db.ListWorkspaceTargetsRow

func (rows targets) ListWorkspaceTargets(context.Context, db.UUID) ([]db.ListWorkspaceTargetsRow, error) {
	return rows, nil
}

// The rows' engine and the one asked for are both the zero id.
func TestSigner_Sign_workspaceScope(t *testing.T) {
	t.Parallel()
	source := execscope.For(targets{
		{EngineCatalogName: "sales", BindingEnabled: true, EngineEnabled: true, CatalogEnabled: true},
		{EngineCatalogName: "payroll", EngineEnabled: true, CatalogEnabled: true}, // binding disabled
	}, db.UUID{}, db.UUID{})
	catalogs, err := source(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	user := userToken(t, jwt.MapClaims{"sub": "user-1", "jti": "token-1"})
	scope, err := testSigner(t, "https://baleia.example.test").Sign(user, catalogs, false)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"sales": "read_write"}
	if got := segment(t, scope, 1)["catalogs"]; !reflect.DeepEqual(got, want) {
		t.Errorf("catalogs = %v, want %v", got, want)
	}
}
