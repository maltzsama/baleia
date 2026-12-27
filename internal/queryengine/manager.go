package queryengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/providers"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/db"
)

// Store is the slice of the database the manager reads.
type Store interface {
	GetEngineWithConnection(ctx context.Context, id db.UUID) (db.GetEngineWithConnectionRow, error)
	GetDefaultTrinoEngine(ctx context.Context) (db.GetDefaultTrinoEngineRow, error)
}

// Manager builds engines from `engines` rows on demand and caches them by
// (id, updated_at). A changed row builds a new instance; the old one is closed
// once its open sessions are closed. It is constructed at the wiring sites
// (docs/adr/0007).
type Manager struct {
	store     Store
	keyring   *crypto.Keyring
	providers *connections.Registry
	dialer    *connections.Dialer
	kinds     *Registry

	// creds fills each session's CatalogToken (#648); nil leaves it empty.
	creds CatalogCredentials

	mu    sync.Mutex
	cache map[[16]byte]*managed
}

// SetCatalogCredentials makes every session the manager's engines open carry
// a CatalogToken from c (#648). Call it before the first Get.
func (m *Manager) SetCatalogCredentials(c CatalogCredentials) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.creds = c
}

// NewManager returns a manager that builds engines of the kinds in kinds; the
// keyring may be nil when no stored connection has credentials.
func NewManager(store Store, keyring *crypto.Keyring, providers *connections.Registry, dialer *connections.Dialer, kinds *Registry) *Manager {
	return &Manager{store: store, keyring: keyring, providers: providers, dialer: dialer, kinds: kinds, cache: map[[16]byte]*managed{}}
}

// HasKind reports whether the manager can build engines of kind.
func (m *Manager) HasKind(kind string) bool { return m.kinds.Has(kind) }

// SessionMove is the SessionMove of kind, nil when it has none.
func (m *Manager) SessionMove(kind string) SessionMove { return m.kinds.SessionMove(kind) }

// Transient builds a one-off engine of kind from a connection's config,
// dialing through the manager's dialer: never cached (a connection test, #12).
// The caller closes it.
func (m *Manager) Transient(ctx context.Context, kind string, cfg connections.Config) (Engine, error) {
	return m.kinds.Transient(ctx, kind, cfg, m.dialer)
}

// Get returns the engine of an `engines` row.
func (m *Manager) Get(ctx context.Context, engineID db.UUID) (Engine, error) {
	row, err := m.store.GetEngineWithConnection(ctx, engineID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, NewError(CodeNotFound, "", "", "engine not found")
	}
	if err != nil {
		return nil, err
	}
	if !row.Engine.Enabled {
		return nil, NewError(CodeUnavailable, row.Engine.Kind, "", "engine is disabled")
	}
	// The engine is built from both rows, so a change to either must retire the
	// cached engine. Keying only on the engine's updated_at misses a connection
	// update (the default Trino connection's URL is rewritten by the bootstrap
	// without touching the engine row): a worker that cached the engine first
	// would keep serving the stale endpoint until it restarts.
	version := row.Engine.UpdatedAt.Time
	if c := row.CatalogConnection.UpdatedAt.Time; c.After(version) {
		version = c
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.cache[engineID.Bytes]; ok {
		if cur.version.Equal(version) {
			return cur, nil
		}
		cur.retire()
		delete(m.cache, engineID.Bytes)
	}

	entry, ok := m.kinds.lookup(row.Engine.Kind)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrKindNotRegistered, row.Engine.Kind)
	}
	cfg, err := m.connectionConfig(row.CatalogConnection)
	if err != nil {
		return nil, err
	}
	er := EngineRow{
		ID:                  uuidString(row.Engine.ID),
		Name:                row.Engine.Name,
		Kind:                row.Engine.Kind,
		Class:               Class(row.Engine.Class),
		IdentityMode:        row.Engine.IdentityMode,
		CredentialsReadOnly: row.CatalogConnection.CredentialsReadOnly,
	}
	eng, err := entry.factory(ctx, er, cfg, m.dialer)
	if err != nil {
		return nil, err
	}
	me := &managed{Engine: eng, version: version, identityMode: er.IdentityMode, credentialsReadOnly: er.CredentialsReadOnly, creds: m.creds}
	m.cache[engineID.Bytes] = me
	return me, nil
}

// DefaultTrino returns the engine of the default Trino cluster. Callers that
// do not know their target's engine yet use it (#13 PR 3 passes the engine id).
func (m *Manager) DefaultTrino(ctx context.Context) (Engine, error) {
	row, err := m.store.GetDefaultTrinoEngine(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, NewError(CodeUnavailable, "trino", "", "no default trino engine is configured")
	}
	if err != nil {
		return nil, err
	}
	return m.Get(ctx, row.Engine.ID)
}

// Close closes every cached engine once its sessions are closed.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, e := range m.cache {
		e.retire()
		delete(m.cache, id)
	}
}

// connectionConfig decrypts the engine's connection. Kinds with a provider
// go through it (#11); others get the raw config and secrets.
func (m *Manager) connectionConfig(conn db.CatalogConnection) (connections.Config, error) {
	plain, err := catalogs.OpenCredentials(conn, m.keyring)
	if err != nil {
		return connections.Config{}, err
	}
	kind := connections.Kind(conn.Type)
	if m.providers != nil {
		cfg, err := providers.FromStored(m.providers, kind, conn.ID, conn.Url, conn.Config, plain)
		if err == nil || !errors.Is(err, connections.ErrUnknownKind) {
			return cfg, err
		}
	}
	cfg := connections.Config{ConnectionID: conn.ID, Kind: kind, Values: map[string]string{}, Secrets: map[string]string{}}
	if len(conn.Config) > 0 {
		if err := json.Unmarshal(conn.Config, &cfg.Values); err != nil {
			return connections.Config{}, fmt.Errorf("decode connection config: %w", err)
		}
	}
	if len(plain) > 0 {
		var secrets map[string]any
		if err := json.Unmarshal(plain, &secrets); err != nil {
			return connections.Config{}, fmt.Errorf("decode connection credentials: %w", err)
		}
		for k, v := range secrets {
			if s, ok := v.(string); ok {
				cfg.Secrets[k] = s
			}
		}
	}
	if cfg.Values["url"] == "" && conn.Url != "" {
		cfg.Values["url"] = conn.Url
	}
	return cfg, nil
}

func uuidString(u db.UUID) string {
	b := u.Bytes
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
