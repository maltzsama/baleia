// Package catalogidentity decides which bearer token a query session hands to
// catalog managers set to per-user identity (#648, docs/adr/0015):
//
//   - a user signed in through an identity provider carries their own
//     access token, and the catalog manager authorizes them;
//   - a user signed in without one (local or LDAP accounts) and work without
//     a user carry the token of the connection behind the session's catalog,
//     and the catalog manager decides as that account;
//   - a user signed in through an identity provider whose token expired and
//     cannot be refreshed carries none: the catalog manager refuses, and the
//     user signs in again. They never fall back to the connection's account,
//     which may reach more than they do.
//
// An engine reached per user (ADR 0032) asks for UserToken instead, which
// never answers with a connection's token.
package catalogidentity

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/providers"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
)

// Store is the subset of db.Querier the resolver reads.
type Store interface {
	GetUserByID(ctx context.Context, id db.UUID) (db.User, error)
	GetManagedConnectionOfEngineCatalog(ctx context.Context, arg db.GetManagedConnectionOfEngineCatalogParams) (db.CatalogConnection, error)
}

// UserTokens returns a user's identity-provider access token, "" when none
// is usable (idptoken.Tokens).
type UserTokens interface {
	Access(ctx context.Context, userID db.UUID) (string, error)
}

// notPerUserTTL is how long a connection found not to be per-user is
// remembered before its config is read again (the key also changes when the
// connection is updated).
const notPerUserTTL = 5 * time.Minute

// Resolver implements queryengine.CatalogCredentials.
type Resolver struct {
	store     Store
	keyring   *crypto.Keyring
	providers *connections.Registry
	users     UserTokens
	logger    *slog.Logger
	now       func() time.Time

	mu    sync.Mutex
	cache map[string]serviceToken // connection id + version -> token
}

type serviceToken struct {
	token  string
	expiry time.Time
}

var _ queryengine.CatalogCredentials = (*Resolver)(nil)

// New returns a resolver. logger nil discards.
func New(store Store, keyring *crypto.Keyring, registry *connections.Registry, users UserTokens, logger *slog.Logger) *Resolver {
	return &Resolver{
		store: store, keyring: keyring, providers: registry, users: users,
		logger: cmp.Or(logger, slog.New(slog.DiscardHandler)), now: time.Now,
		cache: map[string]serviceToken{},
	}
}

// CatalogToken returns the session's bearer token for catalog managers set
// to per-user identity; "" when the session needs none.
func (r *Resolver) CatalogToken(ctx context.Context, engineID string, spec queryengine.SessionSpec) (string, error) {
	tok, fromIDP, err := r.principalToken(ctx, spec.Identity.Principal)
	if err != nil || fromIDP {
		return tok, err
	}
	return r.connectionToken(ctx, engineID, spec.Catalog)
}

// UserToken returns the principal's own identity-provider access token, "" when
// they have none.
func (r *Resolver) UserToken(ctx context.Context, spec queryengine.SessionSpec) (string, error) {
	tok, _, err := r.principalToken(ctx, spec.Identity.Principal)
	return tok, err
}

// principalToken is the token of a principal signed in through an identity
// provider; fromIDP is false for any other account and for no principal.
func (r *Resolver) principalToken(ctx context.Context, principal string) (token string, fromIDP bool, err error) {
	if principal == "" {
		return "", false, nil
	}
	uid, err := uuid.Parse(principal)
	if err != nil {
		return "", false, fmt.Errorf("catalog identity: principal: %w", err)
	}
	id := db.UUID{Bytes: uid, Valid: true}
	user, err := r.store.GetUserByID(ctx, id)
	if err != nil {
		return "", false, fmt.Errorf("catalog identity: principal: %w", err)
	}
	if user.AuthProvider != "oidc" {
		return "", false, nil
	}
	tok, err := r.users.Access(ctx, id)
	if err != nil {
		return "", true, fmt.Errorf("catalog identity: user token: %w", err)
	}
	if tok == "" {
		r.logger.InfoContext(ctx, "no identity-provider token: per-user catalogs will refuse the session until the user signs in again", "user_id", principal)
	}
	return tok, true, nil
}

// connectionToken is the token of the per-user connection behind catalog.
func (r *Resolver) connectionToken(ctx context.Context, engineID, catalog string) (string, error) {
	if catalog == "" {
		return "", nil
	}
	eid, err := uuid.Parse(engineID)
	if err != nil {
		return "", nil // not a stored engine (a transient test engine)
	}
	conn, err := r.store.GetManagedConnectionOfEngineCatalog(ctx, db.GetManagedConnectionOfEngineCatalogParams{
		EngineID: db.UUID{Bytes: eid, Valid: true}, EngineCatalogName: catalog,
	})
	if errors.Is(err, db.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("catalog identity: connection of %s: %w", catalog, err)
	}
	p, err := r.providers.Get(connections.Kind(conn.Type))
	if err != nil {
		return "", nil
	}
	ui, ok := p.(connections.UserIdentity)
	if !ok {
		return "", nil
	}
	key := conn.ID.String() + "@" + conn.UpdatedAt.Time.UTC().Format(time.RFC3339Nano)
	r.mu.Lock()
	cached, hit := r.cache[key]
	r.mu.Unlock()
	if hit && r.now().Before(cached.expiry) {
		return cached.token, nil
	}

	plain, err := catalogs.OpenCredentials(conn, r.keyring)
	if err != nil {
		return "", fmt.Errorf("catalog identity: credentials of %s: %w", catalog, err)
	}
	cfg, err := providers.FromStored(r.providers, connections.Kind(conn.Type), conn.ID, conn.Url, conn.Config, plain)
	if err != nil {
		return "", fmt.Errorf("catalog identity: config of %s: %w", catalog, err)
	}
	if !ui.UserIdentity(cfg) {
		r.remember(key, "", r.now().Add(notPerUserTTL))
		return "", nil
	}
	tok, expiry, err := ui.ServiceToken(ctx, cfg)
	if err != nil {
		return "", fmt.Errorf("catalog identity: token of the %s connection: %w", catalog, err)
	}
	// A token without a stated lifetime (a static token, possibly a secret
	// reference the operator may rotate) is read again on every use.
	if !expiry.IsZero() {
		r.remember(key, tok, expiry)
	}
	return tok, nil
}

func (r *Resolver) remember(key, tok string, expiry time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache[key] = serviceToken{token: tok, expiry: expiry}
}
