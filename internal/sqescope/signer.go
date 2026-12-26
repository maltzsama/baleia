package sqescope

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// scopeType is the typ header SQE expects by default.
const scopeType = "sqe-catalog-scope+jwt"

// lifetime is short because a scope is built for each statement, so a revoked
// catalog stops at the next one; two minutes leave room for clock skew.
const lifetime = 2 * time.Minute

// ErrUserToken is wrapped by Sign when no scope can be bound to the user's token.
var ErrUserToken = errors.New("sqe catalog scope: unusable user token")

// Signer signs the catalog scope that SQE enforces on a user's session.
type Signer struct {
	keys   *Keys
	issuer string
}

// NewSigner trims the issuer's trailing slashes, as SQE does with its own setting.
func NewSigner(keys *Keys, issuer string) (*Signer, error) {
	if keys == nil {
		return nil, fmt.Errorf("sqe catalog scope needs %s", Setting)
	}
	issuer = strings.TrimRight(issuer, "/")
	if issuer == "" {
		return nil, errors.New("sqe catalog scope needs an issuer")
	}
	return &Signer{keys: keys, issuer: issuer}, nil
}

// Sign returns the compact JWS that limits userToken to catalogs, all read_only
// for a read-only operation and read_write otherwise. No error repeats any part
// of the token.
func (s *Signer) Sign(userToken string, catalogs []string, readOnly bool) (string, error) {
	// Not verified: the token came from the identity provider, and SQE and
	// Polaris verify it. A map matches claim names exactly; a struct ignores case.
	user := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(userToken, user); err != nil {
		// The parser's error is dropped because it may quote the token.
		return "", fmt.Errorf("%w: not a JWT", ErrUserToken)
	}
	// SQE binds the scope to the token by these two.
	sub, _ := user["sub"].(string)
	jti, _ := user["jti"].(string)
	if sub == "" || jti == "" {
		return "", fmt.Errorf("%w: no sub or no jti", ErrUserToken)
	}
	mode := "read_write"
	if readOnly {
		mode = "read_only"
	}
	// Never nil: no catalogs must be sent as {}, which reaches nothing.
	scope := make(map[string]string, len(catalogs))
	for _, name := range catalogs {
		if strings.TrimSpace(name) == "" {
			return "", errors.New("sqe catalog scope: blank catalog name")
		}
		scope[name] = mode
	}
	now := time.Now()
	kid, key := s.keys.SigningKey()
	token := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{
		"iss":      s.issuer,
		"sub":      sub,
		"jti":      jti,
		"iat":      now.Unix(),
		"exp":      now.Add(lifetime).Unix(),
		"catalogs": scope,
	})
	token.Header["typ"] = scopeType
	token.Header["kid"] = kid
	signed, err := token.SignedString(key)
	if err != nil {
		return "", fmt.Errorf("sign sqe catalog scope: %w", err)
	}
	return signed, nil
}
