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
// never answers with a connection's token and refuses one that engine would
// not hold to the workspace scope.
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
	"github.com/maltzsama/baleia/internal/auth"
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
	// AccessFromProvider also tells which sign-in provider issued it.
	AccessFromProvider(ctx context.Context, userID db.UUID) (string, db.UUID, error)
}

// SignInClients returns the OAuth client id of a sign-in provider
// (oidclogin.Service).
type SignInClients interface {
	ClientID(ctx context.Context, providerID db.UUID) (string, error)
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
	clients   SignInClients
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
func New(store Store, keyring *crypto.Keyring, registry *connections.Registry, users UserTokens, clients SignInClients, logger *slog.Logger) *Resolver {
	return &Resolver{
		store: store, keyring: keyring, providers: registry, users: users, clients: clients,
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

// UserToken returns the principal's own identity-provider access token, or a
// *queryengine.Error that says why an engine reached per user refuses them
// (ADR 0032). Any other error also opens no session.
func (r *Resolver) UserToken(ctx context.Context, spec queryengine.SessionSpec) (string, error) {
	refuse := func(code queryengine.ErrorCode) (string, error) {
		return "", queryengine.NewUserTokenError(code, "")
	}
	id, fromIDP, err := r.idpUser(ctx, spec.Identity.Principal)
	if err != nil {
		return "", err
	}
	if !fromIDP {
		return refuse(queryengine.CodeUserSignInRequired)
	}
	tok, providerID, err := r.users.AccessFromProvider(ctx, id)
	if err != nil {
		return "", fmt.Errorf("catalog identity: user token: %w", err)
	}
	if tok == "" {
		return refuse(queryengine.CodeUserTokenExpired)
	}
	azp, jti, ok := auth.AccessTokenClaims(tok)
	if !ok {
		return refuse(queryengine.CodeUserTokenUnsupported)
	}
	clientID, err := r.clients.ClientID(ctx, providerID)
	if err != nil {
		return "", fmt.Errorf("catalog identity: client of the sign-in provider: %w", err)
	}
	// SQE ignores the workspace scope for another client's token, and says nothing.
	if clientID == "" || azp != clientID {
		return refuse(queryengine.CodeUserTokenClientMismatch)
	}
	if jti == "" {
		return refuse(queryengine.CodeUserTokenUnsupported)
	}
	return tok, nil
}

// principalToken is the token of a principal signed in through an identity
// provider; fromIDP is false for any other account and for no principal.
func (r *Resolver) principalToken(ctx context.Context, principal string) (token string, fromIDP bool, err error) {
	id, fromIDP, err := r.idpUser(ctx, principal)
	if err != nil || !fromIDP {
		return "", false, err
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

// idpUser is the user behind principal; fromIDP as in principalToken.
func (r *Resolver) idpUser(ctx context.Context, principal string) (id db.UUID, fromIDP bool, err error) {
	if principal == "" {
		return db.UUID{}, false, nil
	}
	uid, err := uuid.Parse(principal)
	if err != nil {
		return db.UUID{}, false, fmt.Errorf("catalog identity: principal: %w", err)
	}
	id = db.UUID{Bytes: uid, Valid: true}
	user, err := r.store.GetUserByID(ctx, id)
	if err != nil {
		return db.UUID{}, false, fmt.Errorf("catalog identity: principal: %w", err)
	}
	return id, user.AuthProvider == "oidc", nil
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
