package api

import (
	"context"
	"log/slog"

	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/catalogs/topology"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/content"
	"github.com/maltzsama/baleia/internal/content/history"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/identity/bikeys"
	"github.com/maltzsama/baleia/internal/identity/idptoken"
	"github.com/maltzsama/baleia/internal/identity/oidclogin"
	"github.com/maltzsama/baleia/internal/metadata"
	"github.com/maltzsama/baleia/internal/metadata/browse"
	"github.com/maltzsama/baleia/internal/monitoring/events"
	"github.com/maltzsama/baleia/internal/realtime"
	"github.com/maltzsama/baleia/internal/resultstore"
	"github.com/maltzsama/baleia/internal/storage"
	"github.com/maltzsama/baleia/internal/store/repo"
	wsaccess "github.com/maltzsama/baleia/internal/workspaces/access"
	"github.com/maltzsama/baleia/internal/workspaces/spaces"
	"go.temporal.io/sdk/client"
	"gorm.io/gorm"
)

// core is what every handler group shares (#365): Baleia's database, the
// connections and engines, the audit trail and the resolved settings. Each
// group embeds the same *core and owns the rest of its state.
type core struct {
	// logger is the process logger (#379); every group logs through it.
	logger *slog.Logger
	// rt is the shared cross-replica backbone (ADR 0022); nil/disabled keeps
	// every cache and limiter process-local.
	rt *realtime.Client
	// queries is the GORM store under the sqlc-shaped interface the services
	// consume. Tests may inject a fake; production always holds *repo.Repo.
	queries db.Querier
	// store is the GORM connection. Production always sets it; fake-only
	// unit tests may leave it nil and inject their querier through queries.
	store *gorm.DB
	// serviceAccounts persists service accounts (#653): GORM when store is
	// configured, sqlc otherwise (#769).
	serviceAccounts serviceAccountStore
	// tx runs dependent writes in one transaction over the GORM store.
	tx txRunner
	// settings is the resolved configuration the handlers read (#363).
	settings Settings
	keyring  *crypto.Keyring
	// oidcLogin and idpTokens are shared with the worker (#648); nil in
	// tests, where the auth group builds its own service.
	oidcLogin *oidclogin.Service
	// dialer is the SSRF-safe dialer outbound calls go through (#12, #378):
	// the identity providers' too (#1393).
	dialer         *connections.Dialer
	idpTokens      *idptoken.Tokens
	temporalClient client.Client
	catalogCache   cacheStore[[]workspaceCatalogEntry]
	// versionCache: engine id@updated_at → version and health, read by the
	// engine listing, the status page and the attention items.
	versionCache cacheStore[engineProbe]
	// functionsCache: binding id → the engine's function catalog (#788),
	// introspected on demand and refreshed hourly.
	functionsCache cacheStore[[]metadata.FunctionReference]
	// s3 is the object storage; stored query results are read through results.
	s3      *storage.S3Client
	results *resultstore.Store
	// bundles keeps the data policy bundles when they are apart from s3.
	bundles datapolicy.ObjectStore
	// connections holds every connection provider (docs/adr/0002).
	connections *connections.Registry
	// engines runs SQL (docs/adr/0002), built at the wiring site.
	engines engineSource
	kinds   engineKinds
	// dialects describe each engine kind's SQL (built once, injected).
	dialects *dialect.Registry
	metrics  apiMetrics
	// monitoringHub fans monitoring changes out to the SSE endpoint (#733).
	monitoringHub *events.Hub
	// audit records security and data operations (#45; call sites #43).
	audit audit.Recorder
	// content is the only writer of saved content and its versions (#34).
	content *content.Service
	// history reads content versions and the trash (#34), for every group
	// that shows a version.
	history *history.Service
	// browse reads the stored metadata of granted catalogs (#18); semantic
	// handlers use it to check a catalog is granted.
	browse *browse.Service
	// spaces stores spaces and their access lists (#131); every group that
	// writes content resolves its target space through it.
	spaces *spaces.Service
	// access answers whether a caller may use a workspace, its targets and
	// principals, and the /auth/me flags.
	access *wsaccess.Service
	// topology reads and edits how catalogs sit on engines.
	topology *topology.Service
	// webhooks persists workspace webhook registrations (#768).
	webhooks *repo.Webhooks
	// biKeys issues and validates workspace-bound BI keys (#708).
	biKeys *bikeys.Service
}

// biSettingsStore is the global BI gateway switch persistence (#711).
type biSettingsStore interface {
	GetBIGatewaySetting(ctx context.Context) (db.BIGatewaySetting, error)
	SetBIGatewayEnabled(ctx context.Context, arg db.SetBIGatewayEnabledParams) (db.BIGatewaySetting, error)
}

// biSettings returns the GORM-backed global BI gateway switch, constructing
// one for handlers built by tests without NewAPI.
func (h *core) biSettings() biSettingsStore {
	if s, ok := h.queries.(biSettingsStore); ok {
		return s
	}
	if h.store != nil {
		return h.repo(h.store)
	}
	return nil
}

// repo builds a store that carries the deployment's data policy mode.
func (h *core) repo(db *gorm.DB) *repo.Repo {
	return repo.New(db, repo.WithDataPoliciesExternal(func() bool { return h.settings.DataPolicy.External }))
}

// dataPoliciesStore builds a data policy store that carries the deployment's
// data policy mode.
func (h *core) dataPoliciesStore() *repo.DataPolicies {
	dp := repo.NewDataPolicies(h.store)
	dp.SetDataPoliciesExternal(func() bool { return h.settings.DataPolicy.External })
	return dp
}

// spacesOver builds the spaces service over store, creating a space and its
// first manager in one transaction of c.
func spacesOver(c *core, store spaces.Store) *spaces.Service {
	if c.store != nil {
		r := c.repo(c.store)
		return spaces.New(r, r.TxSpaces)
	}
	return spaces.New(store, func(ctx context.Context, fn func(spaces.TxStore) error) error {
		return c.inTx(ctx, func(q db.Querier) error { return fn(q) })
	})
}
