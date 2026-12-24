package sqescope

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"slices"
	"strings"
	"testing"
)

func newKey(t *testing.T, curve elliptic.Curve) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// pemOf is the PEM of a x509 Marshal function's result.
func pemOf(block string) func([]byte, error) string {
	return func(der []byte, err error) string {
		if err != nil {
			panic(err)
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: block, Bytes: der}))
	}
}

// thumbprint is RFC 7638 computed apart from the package: json.Marshal writes
// a map's keys in lexicographic order.
func thumbprint(t *testing.T, key *ecdsa.PublicKey) string {
	t.Helper()
	point, err := key.ECDH()
	if err != nil {
		t.Fatal(err)
	}
	b := base64.RawURLEncoding
	x, y := b.EncodeToString(point.Bytes()[1:33]), b.EncodeToString(point.Bytes()[33:])
	members, _ := json.Marshal(map[string]string{"y": y, "x": x, "kty": "EC", "crv": "P-256"}) // cannot fail
	sum := sha256.Sum256(members)
	return b.EncodeToString(sum[:])
}

// TestLoad: the "rotation" rows are the three rollouts of a rotation; both keys
// stay published while replicas of two steps run side by side.
func TestLoad(t *testing.T) {
	t.Parallel()
	a, b, p384 := newKey(t, elliptic.P256()), newKey(t, elliptic.P256()), newKey(t, elliptic.P384())
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ka, kb := thumbprint(t, &a.PublicKey), thumbprint(t, &b.PublicKey)
	ec, pk8, pub := pemOf("EC PRIVATE KEY"), pemOf("PRIVATE KEY"), pemOf("PUBLIC KEY")
	oldKey, newPEM := ec(x509.MarshalECPrivateKey(a)), ec(x509.MarshalECPrivateKey(b))

	for _, tc := range []struct {
		name, primary, secondary string
		kids                     []string
		err                      string
	}{
		{name: "none"},
		{name: "rotation start", primary: oldKey, kids: []string{ka}},
		{name: "rotation new as secondary", primary: oldKey, secondary: newPEM, kids: []string{ka, kb}},
		{name: "rotation swapped", primary: newPEM, secondary: oldKey, kids: []string{kb, ka}},
		{name: "rotation old removed", primary: newPEM, kids: []string{kb}},
		{name: "pkcs8", primary: pk8(x509.MarshalPKCS8PrivateKey(a)), kids: []string{ka}},
		{name: "public secondary", primary: oldKey, secondary: pub(x509.MarshalPKIXPublicKey(&b.PublicKey)), kids: []string{ka, kb}},
		{name: "same key twice", primary: oldKey, secondary: oldKey, kids: []string{ka}},
		{name: "secondary alone", secondary: oldKey, err: SecondarySetting + " is set without " + Setting},
		{name: "public primary", primary: pub(x509.MarshalPKIXPublicKey(&a.PublicKey)), err: Setting + ": a private key"},
		{name: "rsa", primary: pk8(x509.MarshalPKCS8PrivateKey(rsaKey)), err: Setting + ": not a PEM EC"},
		{name: "p384", primary: ec(x509.MarshalECPrivateKey(p384)), err: Setting + ": not a P-256"},
		{name: "p384 public", primary: oldKey, secondary: pub(x509.MarshalPKIXPublicKey(&p384.PublicKey)), err: SecondarySetting + ": not a P-256"},
		{name: "not PEM", primary: pk8([]byte("secret-garbage"), nil), err: Setting + ": not a PEM EC"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			keys, err := Load(tc.primary, tc.secondary)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				for line := range strings.Lines(tc.primary + "\n" + tc.secondary) {
					line = strings.TrimSpace(line)
					if line != "" && !strings.HasPrefix(line, "-----") && strings.Contains(err.Error(), line) {
						t.Fatalf("the error repeats the input: %v", err)
					}
				}
				return
			}
			var kids []string
			for _, k := range keys.Public() {
				kids = append(kids, k.Kid)
			}
			if err != nil || !slices.Equal(kids, tc.kids) {
				t.Fatalf("kids = %v, %v; want %v", kids, err, tc.kids)
			}
			if keys == nil {
				return
			}
			if kid, signer := keys.SigningKey(); kid != kids[0] || thumbprint(t, &signer.PublicKey) != kid {
				t.Errorf("signer = %s, want %s", kid, kids[0])
			}
		})
	}
}
