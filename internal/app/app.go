// Package app is the composition root the API and the worker share (#362): it
// builds the dependency graph both processes need, once, from the
// configuration. Each command adds only what is its own (the HTTP server, or
// the Temporal worker).
package app

import (
	"cmp"
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/maltzsama/baleia/internal/agentauth"
	"github.com/maltzsama/baleia/internal/audit"
	bindtrino "github.com/maltzsama/baleia/internal/bindings/trino"
	"github.com/maltzsama/baleia/internal/bootstrap"
	"github.com/maltzsama/baleia/internal/catalogidentity"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/glue"
	"github.com/maltzsama/baleia/internal/connections/providers"
	"github.com/maltzsama/baleia/internal/connections/sqlite"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/engines"
	"github.com/maltzsama/baleia/internal/identity/idptoken"
	"github.com/maltzsama/baleia/internal/identity/oidclogin"
	"github.com/maltzsama/baleia/internal/metrics"
	"github.com/maltzsama/baleia/internal/monitoring/events"
	"github.com/maltzsama/baleia/internal/obs"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/oracle"
	sqliteengine "github.com/maltzsama/baleia/internal/queryengine/sqlite"
	"github.com/maltzsama/baleia/internal/realtime"
	"github.com/maltzsama/baleia/internal/sqescope"
	"github.com/maltzsama/baleia/internal/storage"
	"github.com/maltzsama/baleia/internal/store"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/temporal/dial"
	"github.com/maltzsama/baleia/internal/trino"
	trinoui "github.com/maltzsama/baleia/internal/trino/ui"
	"github.com/maltzsama/baleia/internal/webhooks"
	"go.temporal.io/sdk/client"
	"gorm.io/gorm"
)

// Options are what differs between the processes.
type Options struct {
	// Service names the process in metrics and traces ("api", "worker").
	Service string
	// PoolSize is the database pool size when BALEIA_DB_MAX_CONNS is unset.
	PoolSize int
	// Logger is the process logger (obs.NewLogger); nil discards.
	Logger *slog.Logger
}

// identityProviderTimeout bounds each call to an OIDC identity provider.
const identityProviderTimeout = 15 * time.Second

// Core is the shared dependency graph. Close releases it.
type Core struct {
	Config *config.Config
	// Logger is injected into every component that logs (#379).
	Logger  *slog.Logger
	Metrics *metrics.Registry
	// Notifier is the cross-process monitoring transport for SSE changes
	// (#733): the shared bus when Redis is configured, the GORM outbox
	// otherwise.
	Notifier events.Transport
	// Outbox is the durable cross-process outbox. It is the monitoring
	// fallback and, with the bus on, the durable source of execution
	// notifications the API relays onto the bus (ADR 0022).
	Outbox *events.Outbox
	// Realtime is the shared cross-replica backbone (ADR 0022). A disabled
	// client (no BALEIA_REDIS_URL) falls back to in-process state.
	Realtime *realtime.Client
	// Queries is the GORM-backed store, kept under the sqlc-shaped interface
	// the services still consume (stage A of #761, ADR 0020).
	Queries db.Querier
	// Store is the GORM connection every domain persists through (ADR 0020).
	Store *gorm.DB
	// StoreRepo is the GORM-backed store shared by the migrated domains.
	StoreRepo *repo.Repo
	// Keyring seals stored connection credentials; RegistryKeyring is nil
	// when registry encryption is disabled.
	Keyring         *crypto.Keyring
	RegistryKeyring *crypto.Keyring
	// ResultKeyring seals the data key of each stored query result.
	ResultKeyring *crypto.Keyring
	Temporal      client.Client
	// Dialer is the SSRF-safe dialer every outbound connection goes through
	// (docs/adr/0011).
	Dialer      *connections.Dialer
	Connections *connections.Registry
	// Dialects describe the SQL of every engine kind; built once and injected.
	Dialects *dialect.Registry
	// Engines run SQL (docs/adr/0002).
	Engines *queryengine.Manager
	Storage *storage.S3Client
	// Bundles keeps the signed data policy bundles: Storage, unless a
	// BALEIA_DATA_POLICY_S3_* setting gives them a store of their own.
	Bundles datapolicy.ObjectStore
	// TrinoAdmin is the catalog DDL identity (docs/adr/0005); Binder uses it.
	TrinoAdmin *trino.Client
	// OIDC runs OIDC sign-ins and refreshes identity-provider tokens;
	// IDPTokens keeps each user's (#648). The API and the worker share them.
	OIDC      *oidclogin.Service
	IDPTokens *idptoken.Tokens
	// CatalogCredentials fills a session's per-user catalog token (ADR 0015);
	// the BI gateway and the engine manager share it.
	CatalogCredentials queryengine.CatalogCredentials
	// TrinoHTTP is the HTTP client of the default cluster (TRINO_URL): the
	// dialer, the coordinator's CA bundle and Baleia's password login
	// (#646). The worker's Lens monitor uses it too.
	TrinoHTTP *http.Client
	// TrinoCA is the PEM bundle of BALEIA_TRINO_CA_FILE, empty when unset.
	TrinoCA string
	// TrinoUI reads the default cluster's UI API (#1336) with the same service
	// account and CA as TrinoHTTP, but through a form login and a session cookie.
	TrinoUI *trinoui.Client
	Binder  *bindtrino.Binder
	// Audit is best effort: a failed write is counted, never fatal.
	Audit *audit.Postgres
	// DataPolicySigningKey signs the data policy bundles (ADR 0028); nil
	// while BALEIA_DATA_POLICIES is off.
	DataPolicySigningKey *rsa.PrivateKey
	// SQEScopeKeys sign the SQE catalog scope and are published as a JWKS
	// (ADR 0032); nil when no key is set.
	SQEScopeKeys *sqescope.Keys

	closers []func()
}

// New builds the graph. On error everything built so far is released.
func New(ctx context.Context, cfg *config.Config, opts Options) (_ *Core, err error) {
	if opts.Service == "" {
		return nil, ErrNoService
	}
	c := &Core{Config: cfg, Logger: cmp.Or(opts.Logger, slog.New(slog.DiscardHandler))}
	defer func() {
		if err != nil {
			c.Close()
		}
	}()

	// Before anything is dialed, so that a bad key stops the start at once.
	if c.SQEScopeKeys, err = loadSQEScopeKeys(cfg); err != nil {
		return nil, err
	}
	// Credentials and stored results are encrypted with BALEIA_ENCRYPTION_KEY
	// (never JWT_SECRET): there is no start without it.
	if c.Keyring, err = bootstrap.LoadKeyring(cfg); err != nil {
		return nil, fmt.Errorf("credential keyring: %w", err)
	}
	if c.ResultKeyring, err = bootstrap.LoadResultKeyring(cfg); err != nil {
		return nil, fmt.Errorf("result keyring: %w", err)
	}

	shutdownTracing, err := obs.Setup(ctx, c.Logger, cfg.TracingEnabled, opts.Service)
	if err != nil {
		return nil, fmt.Errorf("tracing setup: %w", err)
	}
	// Tracing flushes after everything else is closed. The process context is
	// cancelled by then, so the flush gets its own bounded one.
	c.onClose(func() {
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = shutdownTracing(fctx)
	})

	c.Metrics = metrics.New(opts.Service)
	totalConns := int(cfg.PoolSize(opts.PoolSize))

	backend, err := store.BackendFromDSN(cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("store backend: %w", err)
	}
	c.Store, err = store.Open(ctx, cfg.DatabaseURL, backend, store.Options{
		MaxOpenConns:     totalConns,
		Logger:           c.Logger,
		StatementTimeout: cfg.DBStatementTimeout,
		IdleInTxTimeout:  cfg.DBIdleInTxTimeout,
		LockTimeout:      cfg.DBLockTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("gorm store: %w", err)
	}
	c.onClose(func() { _ = store.Close(c.Store) })
	sqlDB, err := c.Store.DB()
	if err != nil {
		return nil, fmt.Errorf("store pool: %w", err)
	}
	c.Metrics.WatchDBPool(sqlDB.Stats)
	c.StoreRepo = repo.New(c.Store)
	c.StoreRepo.SetDataPoliciesExternal(func() bool { return c.Config.DataPolicies == config.DataPoliciesExternal })
	c.Queries = c.StoreRepo
	c.Outbox = events.NewOutbox(c.Store)

	c.Realtime, err = realtime.Open(ctx, realtime.Options{URL: cfg.RedisURL, Prefix: cfg.RedisPrefix})
	if err != nil {
		return nil, fmt.Errorf("redis: %w", err)
	}
	c.onClose(func() { _ = c.Realtime.Close() })
	if c.Realtime.Enabled() {
		c.Notifier = events.NewBus(c.Realtime)
		// A status write and its outbox row commit together; the API relays the
		// row onto the bus (ADR 0022).
		c.StoreRepo.SetEnqueue(func(tx *gorm.DB, channel, payload string) error {
			if channel == "webhook" && !cfg.WebhooksEnabled {
				return nil
			}
			return c.Outbox.NotifyTx(tx, channel, payload)
		})
	} else {
		c.Notifier = c.Outbox
	}

	if c.RegistryKeyring, err = bootstrap.LoadRegistryKeyring(cfg); err != nil {
		return nil, fmt.Errorf("registry keyring: %w", err)
	}

	temporalMetrics, flushTemporal := c.Metrics.TemporalHandler()
	c.onClose(func() { _ = flushTemporal() })
	if c.Temporal, err = dial.Temporal(ctx, c.Logger, cfg.TemporalHost, cfg.TemporalNamespace, temporalMetrics, 30*time.Second, obs.ClientInterceptors()); err != nil {
		return nil, fmt.Errorf("temporal: %w", err)
	}
	c.onClose(c.Temporal.Close)

	c.Dialer, err = connections.NewDialer(connections.DialerOptions{
		DenyCIDRs:  cfg.ConnectionsDenyCIDRs,
		AllowCIDRs: cfg.ConnectionsAllowCIDRs,
	})
	if err != nil {
		return nil, fmt.Errorf("invalid connection network settings: %w", err)
	}
	if cfg.DataPoliciesEnabled() {
		if c.DataPolicySigningKey, err = loadDataPolicySigningKey(cfg); err != nil {
			return nil, err
		}
	}
	envAllow, err := connections.ParseEnvAllow(cfg.SecretEnvAllow)
	if err != nil {
		return nil, err
	}
	c.Dialects = dialect.NewRegistry()
	pOpts := providers.Options{
		Dialects:   c.Dialects,
		IncludeSQE: cfg.SQEEnabled,
		Secrets: connections.SecretResolver{
			FileBaseDir: cfg.SecretFileBaseDir,
			EnvAllow:    envAllow,
			SystemEnv:   []string{bootstrap.TrinoPasswordEnv},
		},
		SQLite: sqlite.Options{Root: cfg.SQLiteRoot, AllowWrite: cfg.SQLiteAllowWrite, Logger: c.Logger},
		Glue:   glue.Options{AllowAmbientCredentials: cfg.AllowAmbientAWSCredentials, AllowInsecureEndpoint: cfg.GlueAllowInsecureEndpoint},
	}
	c.Connections, err = providers.New(c.Dialer, pOpts)
	if err != nil {
		return nil, fmt.Errorf("connection providers: %w", err)
	}
	var sqeSigner *sqescope.Signer
	if cfg.SQEEnabled {
		if sqeSigner, err = sqescope.NewSigner(c.SQEScopeKeys, cfg.PublicURL); err != nil {
			return nil, err
		}
	}
	// The SQLite engine confines files to the same root the provider uses
	// (docs/adr/0011).
	kinds, err := engines.NewRegistry(engines.Options{
		IncludeSQE: cfg.SQEEnabled,
		SQESigner:  sqeSigner,
		Dialects:   c.Dialects,
		SQLite:     sqliteengine.Options{Root: cfg.SQLiteRoot, AllowWrite: cfg.SQLiteAllowWrite},
		Oracle:     oracle.Options{LOBMaxBytes: cfg.OracleLOBMaxBytes},
		Logger:     c.Logger,
	})
	if err != nil {
		return nil, fmt.Errorf("engine kinds: %w", err)
	}
	c.Engines = queryengine.NewManager(c.Queries, c.Keyring, c.Connections, c.Dialer, kinds)
	// Catalog managers set to per-user identity authorize each user with
	// their identity-provider token, carried by every query session (#648).
	oidcStore := oidclogin.Store(c.StoreRepo)
	tokenStore := idptoken.Store(c.StoreRepo)
	tokenTx := c.StoreRepo.TxIDPToken
	c.OIDC = oidclogin.New(oidcStore, c.Queries, c.Keyring, oidclogin.DiscoverIssuer(c.Dialer.HTTPClient(identityProviderTimeout)), oidclogin.Config{
		PublicURL: cfg.PublicURL,
		CacheTTL:  time.Hour,
		Logger:    c.Logger,
	})
	c.IDPTokens = idptoken.New(tokenStore, tokenTx, c.Keyring, c.OIDC, c.Logger)
	c.OIDC.SetTokens(c.IDPTokens)
	c.CatalogCredentials = catalogidentity.New(c.Queries, c.Keyring, c.Connections, c.IDPTokens, c.OIDC, c.Logger)
	c.Engines.SetCatalogCredentials(c.CatalogCredentials)

	c.Storage, err = storage.New(storage.Options{
		Endpoint:  cfg.S3Endpoint,
		AccessKey: cfg.S3AccessKey,
		SecretKey: cfg.S3SecretKey,
		Bucket:    cfg.S3Bucket,
		Region:    cfg.S3Region,
		UseSSL:    cfg.S3UseSSL,
		Logger:    c.Logger,
	})
	if err != nil {
		return nil, err
	}
	// Storage() registers its collectors: once, shared by both clients.
	storageMetrics := c.Metrics.Storage()
	c.Storage.SetMetrics(storageMetrics)
	if c.Bundles, err = newBundleStore(cfg, c.Storage, c.Logger, storageMetrics); err != nil {
		return nil, err
	}

	if cfg.TrinoCAFile != "" {
		ca, err := os.ReadFile(cfg.TrinoCAFile)
		if err != nil {
			return nil, fmt.Errorf("BALEIA_TRINO_CA_FILE: %w", err)
		}
		c.TrinoCA = string(ca)
	}
	hc, err := trino.Authenticated(c.Dialer.HTTPClient(60*time.Second), cfg.TrinoAdminUser, cfg.TrinoPassword, c.TrinoCA)
	if err != nil {
		return nil, fmt.Errorf("default trino client: %w", err)
	}
	c.TrinoHTTP = obs.WrapHTTPClient(hc)
	// The UI API wants its own client: a form login and a cookie, not Basic.
	uiHC := c.Dialer.HTTPClient(60 * time.Second)
	if c.TrinoCA != "" {
		if uiHC, err = trino.WithRootCAs(uiHC, c.TrinoCA); err != nil {
			return nil, fmt.Errorf("trino ui client: %w", err)
		}
	}
	c.TrinoUI = trinoui.New(cfg.TrinoURL, cfg.TrinoAdminUser, cfg.TrinoPassword, obs.WrapHTTPClient(uiHC))
	c.TrinoAdmin = trino.NewWithHTTPClient(cfg.TrinoURL, cfg.TrinoAdminUser, c.TrinoHTTP)
	c.Binder = bindtrino.New(c.Logger, c.TrinoAdmin, c.Queries).WithRegistryKeyring(c.RegistryKeyring).
		WithIcebergMinRetention(cfg.MaintenanceMinRetention()).
		WithProviders(c.Connections)
	c.Audit = audit.NewPostgres(c.Logger, c.StoreRepo, c.Connections.SecretKeys(), c.Metrics.Audit().WriteFailed)
	if c.Realtime.Enabled() && cfg.WebhooksEnabled {
		c.Audit.SetWebhook(func(ctx context.Context, ev webhooks.Event) {
			_ = c.Outbox.Notify(ctx, "webhook", ev.Marshal())
		})
	}
	return c, nil
}

// onClose registers f to run on Close, in reverse order of registration.
func (c *Core) onClose(f func()) { c.closers = append(c.closers, f) }

// AgentTokens is the GORM-backed agent-token store, or sqlc in tests without
// one.
func (c *Core) AgentTokens() agentauth.Store {
	if c.StoreRepo != nil {
		return c.StoreRepo
	}
	return c.Queries
}

// Close releases the graph, last built first. It is safe to call twice.
func (c *Core) Close() {
	for i := len(c.closers) - 1; i >= 0; i-- {
		c.closers[i]()
	}
	c.closers = nil
}

// ErrNoService is returned by New when Options.Service is empty.
var ErrNoService = errors.New("app: Options.Service is required")

// newBundleStore chooses where the data policy bundles are written and read.
func newBundleStore(cfg *config.Config, results *storage.S3Client, logger *slog.Logger, m *metrics.Storage) (datapolicy.ObjectStore, error) {
	o, separate, err := cfg.DataPolicyStorage()
	if err != nil {
		return nil, err
	}
	if !separate {
		return results, nil
	}
	o.Logger = logger
	own, err := storage.New(o)
	if err != nil {
		return nil, fmt.Errorf("data policy bundle store: %w", err)
	}
	own.SetMetrics(m)
	return &datapolicy.FallbackStore{Primary: own, Legacy: results}, nil
}

// loadDataPolicySigningKey resolves BALEIA_DATA_POLICY_SIGNING_KEY, normally
// an @baleia-secret reference to a mounted Secret, and parses the key. A
// deployment with data policies on does not start without it.
func loadDataPolicySigningKey(cfg *config.Config) (*rsa.PrivateKey, error) {
	// The operator sets this value, not a connection writer: it may name any
	// variable of the environment.
	operator := connections.SecretResolver{FileBaseDir: cfg.SecretFileBaseDir, EnvAllow: []string{"*"}}
	text, err := operator.Resolve(cfg.DataPolicySigningKey)
	if err != nil {
		return nil, fmt.Errorf("BALEIA_DATA_POLICY_SIGNING_KEY: %w", err)
	}
	key, err := datapolicy.ParseSigningKey(text)
	if err != nil {
		return nil, fmt.Errorf("BALEIA_DATA_POLICY_SIGNING_KEY: %w", err)
	}
	return key, nil
}

// loadSQEScopeKeys resolves both settings like the data policy key.
func loadSQEScopeKeys(cfg *config.Config) (*sqescope.Keys, error) {
	operator := connections.SecretResolver{FileBaseDir: cfg.SecretFileBaseDir, EnvAllow: []string{"*"}}
	settings := [2]string{sqescope.Setting, sqescope.SecondarySetting}
	pems := [2]string{cfg.SQEScopeKey, cfg.SQEScopeKeySecondary}
	for i, value := range pems {
		if value == "" {
			continue
		}
		text, err := operator.Resolve(value)
		// An empty file or variable is a mistake, not an unset key.
		if err == nil && text == "" {
			err = errors.New("the reference resolves to nothing")
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", settings[i], err)
		}
		pems[i] = text
	}
	return sqescope.Load(pems[0], pems[1])
}
