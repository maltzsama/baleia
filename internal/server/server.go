package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/agentpolicy"
	"github.com/maltzsama/baleia/internal/api"
	"github.com/maltzsama/baleia/internal/app"
	"github.com/maltzsama/baleia/internal/assistant"
	assistantllm "github.com/maltzsama/baleia/internal/assistant/llm"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/bigateway"
	"github.com/maltzsama/baleia/internal/clientip"
	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/mcp"
	"github.com/maltzsama/baleia/internal/metrics"
	monitoringevents "github.com/maltzsama/baleia/internal/monitoring/events"
	"github.com/maltzsama/baleia/internal/monitoring/queryevents"
	"github.com/maltzsama/baleia/internal/obs"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/realtime"
	"github.com/maltzsama/baleia/internal/resultstore"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/trinoidentity"
	"github.com/maltzsama/baleia/internal/ws"
	"github.com/maltzsama/baleia/internal/wsticket"
	"gorm.io/gorm"
)

type Server struct {
	// serviceAccounts authenticates service accounts by their identity
	// provider's client-credentials token (#653).
	serviceAccounts serviceAccountAuth
	logger          *slog.Logger
	cfg             *config.Config
	mux             *chi.Mux
	store           *gorm.DB
	queries         db.Querier
	metrics         *metrics.Registry
	// storage holds the data policy bundles OPA downloads (ADR 0028).
	storage datapolicy.ObjectStore

	handlers *api.API
	// background is the handlers' work that outlives a request; Run waits
	// for it on shutdown.
	background drainer
	// queryEvents records Trino's query events (#406); nil when
	// BALEIA_TRINO_EVENTS_TOKEN is unset.
	queryEvents *queryevents.Ingester
	strict      api.ServerInterface
	ws          *ws.Handler
	mcp         *mcp.Server // nil unless agents are enabled
	// biGateway is the separate BI listener (ADR 0017); nil unless
	// BALEIA_BI_GATEWAY_ADDR is set.
	biGateway http.Handler
	// clientIPs resolves the client address of a request once, for the
	// per-IP limits and the audit trail.
	clientIPs *clientip.Resolver
	// frameAncestors are the origins allowed to embed the app, in the form of
	// a Content-Security-Policy source list; empty forbids framing.
	frameAncestors []string
	// rl and authLimiter run cleanup goroutines; Run stops them on shutdown.
	rl               *RateLimiter
	authLimiter      *AuthRouteLimiter
	onRefreshLimited func()
}

// drainer waits, until ctx ends, for work left running in the background.
type drainer interface {
	Drain(ctx context.Context) error
}

// New builds the API on the shared graph (internal/app). ctx is the process
// context: background work started here (the assistant's in-process MCP
// session and sweeper) ends with it.
func New(ctx context.Context, core *app.Core) (*Server, error) {
	cfg := core.Config
	s := &Server{logger: core.Logger, cfg: cfg, mux: chi.NewRouter(), store: core.Store, queries: core.Queries, metrics: core.Metrics, storage: core.Bundles}
	proxies, err := clientip.ParseCIDRs(cfg.TrustedProxyCIDRs)
	if err != nil {
		return nil, fmt.Errorf("BALEIA_TRUSTED_PROXY_CIDRS: %w", err)
	}
	s.clientIPs = clientip.NewResolver(proxies)
	if s.frameAncestors, err = config.NormalizeFrameAncestors(cfg.FrameAncestors); err != nil {
		return nil, fmt.Errorf("BALEIA_FRAME_ANCESTORS: %w", err)
	}

	// Monitoring SSE: changes written by the worker reach this process through
	// PostgreSQL LISTEN/NOTIFY, then fan out to connected clients (#733).
	monitoringHub := monitoringevents.NewHub()

	// WebSocket needs a raw connection. The API issues single-use tickets (#26)
	// that the WebSocket handler consumes; the JWT never appears in the URL.
	tickets := wsticket.New()
	tickets.SetBus(core.Realtime)
	// The assistant runner needs the MCP server, which needs these handlers:
	// they get the slot now and the runner once it is built (#363).
	runner := &assistant.RunnerSlot{}
	h, err := api.NewAPI(api.Deps{
		Results: resultstore.New(resultstore.S3(core.Storage), core.StoreRepo, core.ResultKeyring),
		Data:    api.DataDeps{Queries: core.Queries, Store: core.Store},
		Engines: api.EngineDeps{
			Connections: core.Connections,
			Engines:     core.Engines,
			Kinds:       core.Engines,
			Dialects:    core.Dialects,
			Binder:      core.Binder,
			Dialer:      core.Dialer,
		},
		Observability: api.ObservabilityDeps{Audit: core.Audit, Metrics: core.Metrics, Logger: core.Logger},
		Settings:      api.SettingsFromConfig(cfg),
		Keyring:       core.Keyring,
		Temporal:      core.Temporal,
		Storage:       core.Storage,
		Bundles:       core.Bundles,
		WSTickets:     tickets,
		Assistant:     runner,
		Identity:      api.IdentityDeps{OIDC: core.OIDC, IDPTokens: core.IDPTokens},
		Monitoring:    monitoringHub,
		Realtime:      core.Realtime,

		DataPolicySigningKey: core.DataPolicySigningKey,
		SQEScopeKeys:         core.SQEScopeKeys,
	})
	if err != nil {
		return nil, err
	}
	s.handlers = h
	s.background = h
	if cfg.BIGatewayAddr != "" {
		trinoDialect, ok := core.Dialects.ForEngineKind(dialect.Trino)
		if !ok {
			return nil, errors.New("bi gateway: the trino dialect is not registered")
		}
		gw, err := bigateway.New(bigateway.Deps{
			Secret:     []byte(cfg.BIGatewaySecret),
			Keys:       h.BIKeyService(),
			Engines:    core.Engines,
			Scope:      core.StoreRepo,
			Rules:      core.StoreRepo,
			Workspaces: core.StoreRepo,
			Executions: core.StoreRepo,
			Settings:   core.StoreRepo,
			Audit:      core.Audit,
			// The per-key and per-workspace running limits (ADR 0017); 0
			// disables one.
			MaxPerKey:       cfg.BIMaxConcurrentPerKey,
			MaxPerWorkspace: cfg.BIMaxConcurrentPerWorkspace,
			TrinoIdentity: func(ctx context.Context, uid db.UUID) (string, error) {
				return trinoidentity.For(ctx, core.Queries, cfg.TrinoUserIdentity, uid)
			},
			CatalogCredentials: core.CatalogCredentials,
			Dialect:            trinoDialect,
			PublicURL:          cfg.BIGatewayURL,
			Semantic:           h.BISemanticCatalog(cfg.PublicURL),
			Logger:             core.Logger,
		})
		if err != nil {
			return nil, err
		}
		s.biGateway = gw
	}
	if cfg.TrinoEventsToken != "" {
		var snapshotStore queryevents.Store = core.Queries
		if core.StoreRepo != nil {
			snapshotStore = core.StoreRepo
		}
		s.queryEvents = queryevents.New(s.logger, snapshotStore, defaultTrinoID(core.Engines), cfg.TrinoEventsToken, core.Notifier)
	}

	authMetrics := h.AuthMetrics()
	s.onRefreshLimited = func() { authMetrics.Attempt(metrics.AuthRefresh, metrics.OutcomeRateLimited) }
	s.rl = NewRateLimiter(RateLimiterConfig{RequestsPerSecond: cfg.RateLimitRPS, Burst: cfg.RateLimitBurst}, core.Realtime)
	// Strict per-IP limits on the password-guessing surface (#51). With the
	// shared layer they hold across the fleet; without it they are per replica.
	s.authLimiter = NewAuthRouteLimiter([]AuthRouteLimit{
		{Path: "/api/v1/auth/login", Kind: metrics.AuthPassword, Every: time.Minute, Burst: 10},
		{Path: "/api/v1/auth/password-reset/request", Kind: metrics.AuthPasswordResetRequest, Every: 15 * time.Minute, Burst: 5},
		{Path: "/api/v1/auth/password-reset/confirm", Kind: metrics.AuthPasswordResetConfirm, Every: 15 * time.Minute, Burst: 10},
	}, func(kind string) { authMetrics.Attempt(kind, metrics.OutcomeRateLimited) }, core.Realtime)

	var store wsStore = core.Queries
	if core.StoreRepo != nil {
		store = core.StoreRepo
	}
	s.ws = ws.New(s.logger, wsQuerier{q: store}, cfg.JWTSecret, core.Temporal, cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Bucket, cfg.S3UseSSL)
	s.ws.SetTickets(tickets)
	s.ws.SetBus(core.Realtime)

	var saAuth serviceAccountAuth
	if core.OIDC != nil {
		saAuth = core.OIDC.ServiceAccountForToken
	}
	s.serviceAccounts = saAuth
	s.strict = api.NewStrictHandlerWithOptions(h, []api.StrictMiddlewareFunc{
		authMiddlewareFunc(cfg.JWTSecret, core.Queries, saAuth),
		csrfMiddleware,
		refreshCookieMiddleware(cfg),
		oidcMiddleware(cfg),
	}, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  strictRequestError,
		ResponseErrorHandlerFunc: s.strictResponseError,
	})

	// The MCP surface is mounted outside /api/v1: agent tokens are valid only
	// here (#58), and the streamable handler authenticates every request.
	if cfg.AgentsEnabled {
		gate := agentpolicy.NewGate(core.Queries, engineCapabilities{h: h}, h.AgentCeilings(), core.Dialects)
		gate.SetSharedLimiter(core.Realtime)
		gate.SetObserver(core.Metrics.Agent())
		gate.SetQueueing(cfg.WorkloadEnabled)
		s.mcp = mcp.New(s.logger, h, gate, core.AgentTokens(), mcp.NewAuditHooks(core.Audit), cfg.MCPAllowedOrigins)
		startAssistant(ctx, s.logger, h, s.mcp, core.Dialer, runner, core.Realtime)
	}

	s.routes()
	go monitoringevents.Listen(ctx, s.logger, core.Notifier, monitoringHub)
	if core.Realtime.Enabled() {
		go relayExecutions(ctx, s.logger, core.Outbox, core.Realtime)
	}
	return s, nil
}

// relayExecutions reads the durable execution outbox and publishes a wake-up on
// the bus, so the WebSocket handlers on every replica re-read the execution
// (ADR 0022). Duplicates are harmless: the handler only sends a change.
func relayExecutions(ctx context.Context, logger *slog.Logger, outbox *monitoringevents.Outbox, bus *realtime.Client) {
	for ctx.Err() == nil {
		err := outbox.Listen(ctx, "execution", nil, func(payload string) {
			if perr := bus.Publish(ctx, "execution:"+payload, []byte("changed")); perr != nil && logger != nil {
				logger.WarnContext(ctx, "execution relay: publish failed", "err", perr)
			}
		})
		if ctx.Err() != nil {
			return
		}
		if logger != nil {
			logger.WarnContext(ctx, "execution relay: outbox listen returned", "err", err)
		}
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return
		}
	}
}

// startAssistant provisions the assistant (#62) when the agents feature is
// on. It runs turns through an in-memory MCP client, so the same gate and
// audit hooks apply.
func startAssistant(
	ctx context.Context,
	logger *slog.Logger,
	h *api.API,
	mcpServer *mcp.Server,
	dialer *connections.Dialer,
	slot *assistant.RunnerSlot,
	bus *realtime.Client,
) {
	svc := h.AssistantService()
	if svc == nil {
		return
	}
	session, err := mcpServer.InProcessClient(ctx)
	if err != nil {
		logger.WarnContext(ctx, "assistant disabled: in-process MCP client", "err", err)
		return
	}
	runner := assistant.NewRunner(logger, svc, nil, assistant.NewMCPToolCaller(session))
	runner.SetBus(bus)
	// Without stored settings the runner starts with no provider; saving the
	// settings sets one.
	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	settings, err := svc.Settings(sctx)
	switch {
	case err != nil:
		logger.WarnContext(ctx, "assistant: settings not loaded at startup", "err", err)
	case settings.Enabled && settings.Provider != nil && settings.Model != nil:
		if key, err := svc.APIKey(sctx); err != nil {
			logger.WarnContext(ctx, "assistant: API key not loaded at startup", "err", err)
		} else {
			client := obs.WrapHTTPClient(dialer.HTTPClient(assistantllm.ClientTimeout))
			runner.SetProvider(assistantllm.NewHTTPProvider(client, *settings.Provider, derefString(settings.BaseUrl), key, *settings.Model))
		}
	}
	slot.Store(runner)
	go runner.RunSweeper(ctx, 30*time.Second)
}

// routes mounts what New built; it builds nothing (#362).
func (s *Server) routes() {
	s.mux.Use(s.clientIPs.Middleware)
	s.mux.Use(securityHeaders(s.frameAncestors))
	s.mux.Use(middleware.RequestID)
	s.mux.Use(obs.RouteName)               // names the tracing span after chi has routed (#47)
	s.mux.Use(s.metrics.HTTP().Middleware) // route templates, never raw paths (#87)
	s.mux.Use(RequestIDHeader)
	s.mux.Use(StructuredLogger(s.logger))
	s.mux.Use(middleware.Recoverer)

	s.mux.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Readiness: the API is ready when the database answers a ping. Kubernetes
	// and the smoke script poll this before sending traffic.
	s.mux.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := pingStore(ctx, s.store); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"unavailable"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	s.mux.Get("/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "api/swagger.yaml")
	})

	// Prometheus scrape endpoint (#87): no tenant data, gated by the optional
	// BALEIA_METRICS_TOKEN instead of the user JWT.
	if s.cfg.MetricsEnabled {
		metricsHandler := s.metrics.Handler(s.cfg.MetricsToken)
		s.mux.Get("/metrics", func(w http.ResponseWriter, r *http.Request) {
			metricsHandler.ServeHTTP(w, r)
		})
	}

	// A nil *Ingester would be a non-nil http.Handler: pass nil explicitly.
	var events http.Handler
	if s.queryEvents != nil {
		events = s.queryEvents
	}
	mountQueryEvents(s.mux, events)
	s.mountOPA()

	s.mux.Get("/api/v1/ws/workspaces/{id}/executions/{execution_id}", s.ws.StreamExecution)

	if s.mcp != nil {
		s.mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
			s.mcp.Handler().ServeHTTP(w, r)
		})
	}

	s.mux.Route("/api/v1", func(r chi.Router) {
		r.Use(audit.Middleware)
		r.Use(MaxRequestBody(s.cfg.MaxBodyBytes()))
		r.Use(refreshCookieContext)
		r.Use(RateLimitRefreshMiddleware(s.rl, s.onRefreshLimited))
		r.Use(s.authLimiter.Middleware)
		r.Use(OptionalJSONBody)
		api.HandlerFromMux(s.strict, r)

		// Non-oapi routes (dynamic catalog browsing) share the chi auth
		// middleware; handlers read the caller from the request context.
		r.Group(func(r chi.Router) {
			r.Use(chiAuthMiddleware(s.cfg.JWTSecret, s.queries, s.serviceAccounts))
			r.Get("/workspaces/{id}/catalogs", s.handlers.ListWorkspaceCatalogs)
		})
	})

	static := staticHandler(s.queries, "web/build", withHeadTag(analyticsTag(s.cfg)))
	s.mux.Handle("/*", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		static.ServeHTTP(w, r)
	}))
}

// staticUsers tells the static handler whether the first admin exists.
type staticUsers interface {
	HasUsers(ctx context.Context) (bool, error)
}

// engineCapabilities adapts the API's engine registry to agentpolicy.
type engineCapabilities struct{ h *api.API }

func (e engineCapabilities) ReadOnly(ctx context.Context, id db.UUID) (queryengine.ReadOnlySupport, error) {
	return e.h.EngineReadOnly(ctx, id)
}

// http.FileServer does not know .webmanifest, so it would sniff the PWA
// manifest as text/plain; browsers expect application/manifest+json.
func init() {
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// movedRoutes are app routes that moved; their old URLs answer with a
// permanent redirect so links and bookmarks keep working. The client router
// redirects too, for navigation inside the app.
var movedRoutes = map[string]string{
	"/settings/profile":  "/profile",
	"/settings/api-keys": "/profile/api-keys",
}

// staticHandler serves the SPA. The root is the app shell, never the directory
// listing of the build, and a prerendered .html file redirects to its
// extensionless route so the client router matches it.
func staticHandler(users staticUsers, dir string, opts ...staticOption) http.Handler {
	var sc staticConfig
	for _, opt := range opts {
		opt(&sc)
	}
	shell := shellHandler(dir, sc.headTag)
	fileServer := http.FileServer(http.Dir(dir))
	// Once the first admin exists the install never goes back to setup, so
	// the answer is cached and the database is no longer asked (#375).
	var setUp atomic.Bool
	configured := func(ctx context.Context) bool {
		if setUp.Load() {
			return true
		}
		ok, err := users.HasUsers(ctx)
		if err == nil && ok {
			setUp.Store(true)
		}
		return err == nil && ok
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path

		if strings.HasPrefix(path, "/api/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}

		// The target is a fixed route: nothing from the request reaches the
		// Location header (the profile pages read no query).
		if to, ok := movedRoutes[strings.TrimSuffix(path, "/")]; ok {
			http.Redirect(w, r, to, http.StatusPermanentRedirect)
			return
		}

		if path == "/" || path == "/setup" || strings.HasSuffix(path, ".html") {
			configured := configured(r.Context())

			if !configured && path != "/setup" {
				http.Redirect(w, r, "/setup", http.StatusFound)
				return
			}
			if configured && path == "/setup" {
				http.Redirect(w, r, "/", http.StatusFound)
				return
			}
			if path == "/" {
				shell(w, r)
				return
			}
			if strings.HasSuffix(path, ".html") && path != "/app.html" {
				target := strings.TrimSuffix(path, ".html")
				// A protocol-relative path (//evil.com/x, or /\evil.com/x which
				// browsers normalize to it) would redirect off-origin (#620).
				if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") || strings.HasPrefix(target, "/\\") {
					http.NotFound(w, r)
					return
				}
				http.Redirect(w, r, target, http.StatusFound) // #nosec G710 -- target is a single-slash relative path; // and /\ are rejected above
				return
			}
		}

		// A route that is also a build directory (/connections holds the
		// prerendered connections/new.html) is the app, never a listing.
		// The path is cleaned as a rooted one, so ".." cannot make this look
		// outside the build and answer differently for a file that exists.
		fullPath := filepath.Join(dir, filepath.Clean("/"+path))
		if info, err := os.Stat(fullPath); os.IsNotExist(err) || (err == nil && info.IsDir()) {
			shell(w, r)
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}

// serviceAccountAuth authenticates a service account by its identity
// provider's client-credentials token (#653); nil disables it.
type serviceAccountAuth func(ctx context.Context, raw string) (db.User, error)

// sessionStore is what a bearer check reads: the account and the liveness of
// the session an access token is bound to. db.Querier satisfies it.
type sessionStore interface {
	GetUserByID(ctx context.Context, id db.UUID) (db.User, error)
	LiveRefreshFamily(ctx context.Context, familyID db.UUID) (bool, error)
}

// errSessionCheck marks a failure to verify a session, as opposed to a token
// that was verified and refused. It is a 503, never a 401: a client that gets
// a 401 refreshes or signs out.
var errSessionCheck = errors.New("session check unavailable")

// bearerContext authenticates a bearer token: a Baleia access token, else a
// service account's client-credentials token.
//
// An access token is only a claim to a session (#1030): the account must still
// exist and be active, the session (refresh family) must still be live, and the
// role is the account's current one, not the claim's. Logout, suspension,
// removal and a role change therefore apply on the next request, on every
// replica, with or without Redis. A token without a session id is refused.
func bearerContext(ctx context.Context, token, secret string, store sessionStore, sa serviceAccountAuth) (context.Context, bool, error) {
	if claims, err := auth.ParseToken(token, secret); err == nil {
		user, ok, err := verifySession(ctx, store, claims)
		if err != nil || !ok {
			return ctx, false, err
		}
		ctx = context.WithValue(ctx, auth.ContextKeyUserID, user.ID.String())
		ctx = context.WithValue(ctx, auth.ContextKeyRole, user.Role)
		return audit.WithAuthMethod(ctx, audit.AuthAccessToken), true, nil
	}
	if sa == nil {
		return ctx, false, nil
	}
	user, err := sa(ctx, token)
	if err != nil {
		return ctx, false, nil
	}
	ctx = context.WithValue(ctx, auth.ContextKeyUserID, user.ID.String())
	ctx = context.WithValue(ctx, auth.ContextKeyRole, user.Role)
	return audit.WithAuthMethod(ctx, audit.AuthClientToken), true, nil
}

// verifySession checks the claims against the account and the session. ok is
// false for a refused token; err is set when the check itself failed.
func verifySession(ctx context.Context, store sessionStore, claims *auth.Claims) (db.User, bool, error) {
	var uid, sid db.UUID
	if uid.Scan(claims.UserID) != nil || sid.Scan(claims.SessionID) != nil || claims.SessionID == "" {
		return db.User{}, false, nil
	}
	user, err := store.GetUserByID(ctx, uid)
	if errors.Is(err, db.ErrNoRows) {
		return db.User{}, false, nil
	}
	if err != nil {
		return db.User{}, false, fmt.Errorf("%w: %w", errSessionCheck, err)
	}
	if auth.RequireActive(user.Status) != nil {
		return db.User{}, false, nil
	}
	// A role change must invalidate an access token even if the best-effort
	// refresh-family revocation could not be written. The role claim is not
	// authoritative, but a mismatch proves that the token predates the
	// account's current authorization state.
	if claims.Role != user.Role {
		return db.User{}, false, nil
	}
	live, err := store.LiveRefreshFamily(ctx, sid)
	if err != nil {
		return db.User{}, false, fmt.Errorf("%w: %w", errSessionCheck, err)
	}
	return user, live, nil
}

// writeBearerFailure answers a refused bearer token: 503 when the session could
// not be checked, 401 otherwise.
func writeBearerFailure(w http.ResponseWriter, err error) {
	if errors.Is(err, errSessionCheck) {
		writeAuthError(w, http.StatusServiceUnavailable, "service_unavailable", "session check unavailable")
		return
	}
	writeAuthError(w, http.StatusUnauthorized, "unauthorized", "invalid token")
}

func authMiddlewareFunc(secret string, queries db.Querier, sa serviceAccountAuth) api.StrictMiddlewareFunc {
	publicOps := map[string]bool{
		"GetSetupStatus":       true,
		"GetSQEScopeKeys":      true,
		"CreateFirstAdmin":     true,
		"Login":                true,
		"ListAuthProviders":    true,
		"ListOIDCProviders":    true,
		"OidcRedirect":         true,
		"OidcCallback":         true,
		"RequestPasswordReset": true,
		"ConfirmPasswordReset": true,
		"RefreshToken":         true,
		// Logout authenticates by the refresh cookie it revokes: it must work
		// without an access token, which the browser does not send (#263).
		"Logout": true,
	}

	return func(f api.StrictHandlerFunc, operationID string) api.StrictHandlerFunc {
		return func(ctx context.Context, w http.ResponseWriter, r *http.Request, args any) (any, error) {
			// API keys are checked before the public operations so a key can
			// never reach /auth/* (#276).
			if raw := r.Header.Get("X-Api-Key"); raw != "" {
				if apiKeyForbidden(r.URL.Path) {
					writeAuthError(w, http.StatusForbidden, "forbidden", "api keys cannot call this route")
					return nil, nil
				}
				apiCtx, ok := authenticateAPIKey(ctx, queries, raw)
				if !ok {
					writeAuthError(w, http.StatusUnauthorized, "unauthorized", "invalid api key")
					return nil, nil
				}
				return f(apiCtx, w, r, args)
			}

			if publicOps[operationID] {
				return f(ctx, w, r, args)
			}

			token := extractToken(r)
			if token == "" {
				writeAuthError(w, http.StatusUnauthorized, "unauthorized", "missing token")
				return nil, nil
			}
			// Agent tokens are valid only on /mcp (#59). Every REST surface
			// rejects them explicitly instead of parsing them as a JWT.
			if auth.IsAgentToken(token) {
				writeAuthError(w, http.StatusUnauthorized, "agent_token_not_allowed", "agent tokens are only valid on /mcp")
				return nil, nil
			}

			ctx, ok, err := bearerContext(ctx, token, secret, queries, sa)
			if !ok {
				writeBearerFailure(w, err)
				return nil, nil
			}
			return f(ctx, w, r, args)
		}
	}
}

func chiAuthMiddleware(secret string, queries db.Querier, sa serviceAccountAuth) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if raw := r.Header.Get("X-Api-Key"); raw != "" {
				if apiKeyForbidden(r.URL.Path) {
					writeAuthError(w, http.StatusForbidden, "forbidden", "api keys cannot call this route")
					return
				}
				ctx, ok := authenticateAPIKey(r.Context(), queries, raw)
				if !ok {
					writeAuthError(w, http.StatusUnauthorized, "unauthorized", "invalid api key")
					return
				}
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			token := extractToken(r)
			if token == "" {
				writeAuthError(w, http.StatusUnauthorized, "unauthorized", "missing token")
				return
			}
			if auth.IsAgentToken(token) {
				writeAuthError(w, http.StatusUnauthorized, "agent_token_not_allowed", "agent tokens are only valid on /mcp")
				return
			}
			ctx, ok, err := bearerContext(r.Context(), token, secret, queries, sa)
			if !ok {
				writeBearerFailure(w, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func apiKeyForbidden(path string) bool {
	return strings.HasPrefix(path, "/api/v1/auth/") ||
		path == "/api/v1/me/password" ||
		strings.HasPrefix(path, "/api/v1/api-keys") ||
		// Agent management and token minting accept user JWTs only (#59): no
		// API key and no agent token may mint another agent token.
		strings.HasPrefix(path, "/api/v1/agents")
}

func authenticateAPIKey(ctx context.Context, queries db.Querier, raw string) (context.Context, bool) {
	key, err := queries.GetAPIKeyByHash(ctx, auth.HashAPIKey(raw))
	if err != nil {
		return ctx, false
	}
	// A BI key (ADR 0017) is only valid at the BI gateway, never on the API.
	if key.Kind != "" && key.Kind != "user" {
		return ctx, false
	}
	if key.ExpiresAt.Valid && !key.ExpiresAt.Time.After(time.Now()) {
		return ctx, false
	}
	if !slices.Contains(key.Scopes, "*") {
		return ctx, false
	}
	user, err := queries.GetUserByID(ctx, key.UserID)
	if err != nil {
		return ctx, false
	}
	// A suspended user cannot use an API key (#283). The response stays the
	// uniform "invalid api key" so the key's owner is not revealed.
	if err := auth.RequireActive(user.Status); err != nil {
		return ctx, false
	}
	ctx = context.WithValue(ctx, auth.ContextKeyUserID, user.ID.String())
	ctx = context.WithValue(ctx, auth.ContextKeyRole, user.Role)
	ctx = audit.WithAuthMethod(ctx, audit.AuthAPIKey)
	// Best effort; never log the key or its hash.
	// Best effort: a failed touch must not reject a valid key.
	_ = queries.TouchAPIKey(ctx, key.ID)
	return ctx, true
}

func writeAuthError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"code":"` + code + `","message":"` + message + `"}`))
}

func extractToken(r *http.Request) string {
	bearer := r.Header.Get("Authorization")
	if len(bearer) > 7 && bearer[:7] == "Bearer " {
		return bearer[7:]
	}
	if c, err := r.Cookie("token"); err == nil {
		return c.Value
	}
	return ""
}

// Run serves until ctx ends, then drains in-flight requests, and then the
// handlers' background work, for at most HTTPShutdownTimeout, or without a
// deadline when it is zero (#372). A clean shutdown returns nil; background
// work cut at the deadline is logged, not an exit failure. The rate limiters
// stop when Run returns.
func (s *Server) Run(ctx context.Context) error {
	defer s.stopLimiters()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	srv := &http.Server{
		Addr:    ":" + s.cfg.Port,
		Handler: obs.HTTPHandler(s.mux, "http.server"),
		// No ReadTimeout/WriteTimeout: downloads, SSE and WebSockets are
		// long-lived. Slow headers and idle keep-alives are bounded.
		ReadHeaderTimeout: s.cfg.HTTPReadHeaderTimeout,
		IdleTimeout:       s.cfg.HTTPIdleTimeout,
	}
	servers := []*http.Server{srv}
	if s.biGateway != nil {
		servers = append(servers, &http.Server{
			Addr:              s.cfg.BIGatewayAddr,
			Handler:           obs.HTTPHandler(s.biGateway, "http.bi_gateway"),
			ReadHeaderTimeout: s.cfg.HTTPReadHeaderTimeout,
			IdleTimeout:       s.cfg.HTTPIdleTimeout,
		})
	}

	serveErr := make(chan error, len(servers))
	for _, server := range servers {
		go func() { serveErr <- server.ListenAndServe() }()
	}

	shutdown := make(chan error, 1)
	go func() {
		<-runCtx.Done()
		// Zero drains with no deadline.
		sctx, stop := context.WithCancel(context.WithoutCancel(ctx))
		if s.cfg.HTTPShutdownTimeout > 0 {
			sctx, stop = context.WithTimeout(context.WithoutCancel(ctx), s.cfg.HTTPShutdownTimeout)
		}
		defer stop()
		var errs []error
		for _, server := range servers {
			if err := server.Shutdown(sctx); err != nil {
				errs = append(errs, err)
			}
		}
		if s.background != nil {
			if derr := s.background.Drain(sctx); derr != nil {
				s.logger.WarnContext(sctx, "background work still running at shutdown", "err", derr)
			}
		}
		shutdown <- errors.Join(errs...)
	}()

	for range servers {
		if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
			cancel()
			<-shutdown //nolint:errcheck // the serve error is the one to return
			return err
		}
	}
	return <-shutdown
}

// stopLimiters ends the limiters' cleanup goroutines.
func (s *Server) stopLimiters() {
	if s.rl != nil {
		s.rl.Stop()
	}
	if s.authLimiter != nil {
		s.authLimiter.Stop()
	}
}

// pingStore proves the store answers a ping for /readyz.
func pingStore(ctx context.Context, store *gorm.DB) error {
	sqlDB, err := store.DB()
	if err != nil {
		return err
	}
	return sqlDB.PingContext(ctx)
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// defaultTrinoID is the default Trino engine's id: the engine whose
// coordinator posts the query events, as the poller watches it.
func defaultTrinoID(engines interface {
	DefaultTrino(ctx context.Context) (queryengine.Engine, error)
}) queryevents.Engine {
	return func(ctx context.Context) (db.UUID, error) {
		eng, err := engines.DefaultTrino(ctx)
		if err != nil {
			return db.UUID{}, err
		}
		var id db.UUID
		if err := id.Scan(eng.ID()); err != nil {
			return db.UUID{}, fmt.Errorf("default trino engine id: %w", err)
		}
		return id, nil
	}
}

// mountQueryEvents mounts the route Trino's HTTP event listener posts
// completed queries to (#406), authenticated by BALEIA_TRINO_EVENTS_TOKEN, not
// by a user JWT. With ingestion off (nil) the path still answers 404, not the
// SPA fallback's 200, which a listener would take for a delivery.
func mountQueryEvents(mux chi.Router, events http.Handler) {
	if events == nil {
		mux.HandleFunc("/internal/trino/query-events", func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		})
		return
	}
	mux.Post("/internal/trino/query-events", events.ServeHTTP)
}

// mountOPA serves OPA's data policy bundle downloads and status reports (ADR
// 0028). They are off, answering 404, unless BALEIA_DATA_POLICIES=opa and
// BALEIA_OPA_TOKEN are set.
func (s *Server) mountOPA() {
	opa := &datapolicy.OPAHandler{Logger: s.logger}
	if s.cfg.DataPoliciesEnabled() && s.store != nil && s.storage != nil {
		policies := repo.NewDataPolicies(s.store)
		opa.Store, opa.Objects, opa.Token = policies, s.storage, s.cfg.OPAToken
		opa.EngineExists = func(ctx context.Context, id uuid.UUID) (bool, error) {
			_, err := s.queries.GetEngineByID(ctx, db.UUID{Bytes: id, Valid: true})
			if errors.Is(err, db.ErrNoRows) {
				return false, nil
			}
			return err == nil, err
		}
		// Config validation already refused a malformed id.
		if alias, err := uuid.Parse(s.cfg.DefaultEngineID); err == nil {
			opa.DefaultEngineAlias = alias
			opa.DefaultEngine = func(ctx context.Context) (uuid.UUID, error) {
				row, err := s.queries.GetDefaultTrinoEngine(ctx)
				if errors.Is(err, db.ErrNoRows) {
					return uuid.Nil, datapolicy.ErrNotFound
				}
				if err != nil {
					return uuid.Nil, err
				}
				return uuid.UUID(row.Engine.ID.Bytes), nil
			}
		}
	}
	// Literal paths, so the authorization coverage audit sees the routes;
	// they equal datapolicy.BundlePath and datapolicy.StatusPath.
	s.mux.Get("/opa/bundles/baleia.tar.gz", opa.ServeBundle)
	s.mux.Post("/opa/status", opa.ReceiveStatus)
}
