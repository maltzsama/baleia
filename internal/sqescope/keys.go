// Package sqescope holds the ES256 keys of SQE's signed catalog scope (ADR 0032).
package sqescope

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/golang-jwt/jwt/v5"
)

// The two settings, as errors name them.
const (
	Setting          = "BALEIA_SQE_SCOPE_KEY"
	SecondarySetting = "BALEIA_SQE_SCOPE_KEY_SECONDARY"
)

// JWK is one public key of the set. It has no private member by construction.
type JWK struct{ Kty, Crv, X, Y, Kid, Alg, Use string }

// Keys are the key that signs the scope and the set that is published.
type Keys struct {
	signer *ecdsa.PrivateKey
	public []JWK // the signer's first
}

// Load parses the PEM of both settings, "" meaning not set; neither set is nil
// Keys. The secondary never signs, so it may be a public key.
func Load(primary, secondary string) (*Keys, error) {
	if primary == "" {
		if secondary != "" {
			return nil, fmt.Errorf("%s is set without %s", SecondarySetting, Setting)
		}
		return nil, nil
	}
	first, signer, err := readKey(primary)
	if err == nil && signer == nil {
		err = errors.New("a private key is required, not a public one")
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", Setting, err)
	}
	keys := &Keys{signer: signer, public: []JWK{first}}
	if secondary != "" {
		second, _, err := readKey(secondary)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", SecondarySetting, err)
		}
		if second.Kid != first.Kid {
			keys.public = append(keys.public, second)
		}
	}
	return keys, nil
}

// Public returns the set to publish; empty without a key.
func (k *Keys) Public() []JWK {
	if k == nil {
		return nil
	}
	return k.public
}

// SigningKey returns the key that signs a scope and its kid. k must not be nil.
func (k *Keys) SigningKey() (kid string, key *ecdsa.PrivateKey) {
	return k.public[0].Kid, k.signer
}

// readKey reads one P-256 key; private is nil for a public key. No error
// repeats any part of the text, which may be a private key.
func readKey(text string) (jwk JWK, private *ecdsa.PrivateKey, err error) {
	var public *ecdsa.PublicKey
	if private, err = jwt.ParseECPrivateKeyFromPEM([]byte(text)); err == nil {
		public = &private.PublicKey
	} else if public, err = jwt.ParseECPublicKeyFromPEM([]byte(text)); err != nil {
		return jwk, nil, errors.New("not a PEM EC private or public key")
	}
	if public.Curve != elliptic.P256() {
		return jwk, nil, errors.New("not a P-256 key")
	}
	// 0x04, then X and Y, each left-padded to 32 bytes as RFC 7518 requires.
	point, err := public.Bytes()
	if err != nil {
		return jwk, nil, fmt.Errorf("encode public key: %w", err)
	}
	x := base64.RawURLEncoding.EncodeToString(point[1:33])
	y := base64.RawURLEncoding.EncodeToString(point[33:])
	// The kid is the RFC 7638 thumbprint: no setting, and it changes with the key.
	sum := sha256.Sum256([]byte(`{"crv":"P-256","kty":"EC","x":"` + x + `","y":"` + y + `"}`))
	kid := base64.RawURLEncoding.EncodeToString(sum[:])
	return JWK{Kty: "EC", Crv: "P-256", X: x, Y: y, Kid: kid, Alg: "ES256", Use: "sig"}, private, nil
}
