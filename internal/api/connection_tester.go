package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/bindings"
	bindtrino "github.com/maltzsama/baleia/internal/bindings/trino"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/icebergrest"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/store/repo"
)

// Connection tests (#12): the same checks for settings not saved yet and for
// a saved connection. Nothing is persisted, except the registry row of a
// bind check's short-lived catalog, which is always dropped (and swept if a
// crash leaves it).

const (
	checkTimeout      = 10 * time.Second
	bindCheckTimeout  = 15 * time.Second
	ephemeralTTL      = 2 * time.Minute
	ephemeralDropTime = 10 * time.Second
)

// Bounded error codes of a connection test.
const (
	codeUnreachable         = "unreachable"
	codeTLS                 = "tls"
	codeAuthFailed          = "auth_failed"
	codeForbidden           = "forbidden"
	codeNotFound            = "not_found"
	codeTimeout             = "timeout"
	codeProviderUnsupported = "provider_unsupported"
	codeDeniedNetwork       = "connection_denied_network"
	codeEngineUnavailable   = "engine_unavailable"
	codeInternal            = "internal"
)

var codeMessages = map[string]string{
	codeUnreachable:         "the host could not be reached",
	codeTLS:                 "the TLS handshake failed",
	codeAuthFailed:          "the credentials were refused",
	codeForbidden:           "the credentials lack the needed permission",
	codeNotFound:            "the catalog, database or endpoint does not exist",
	codeTimeout:             "the check timed out",
	codeProviderUnsupported: "this connection type cannot be tested",
	codeDeniedNetwork:       "the destination is not an allowed network address",
	codeEngineUnavailable:   "the engine could not run the check",
	codeInternal:            "the check failed",
}

// classifyTestError maps a check's error to a bounded code. The raw error is
// logged by the caller, never returned.
func classifyTestError(err error) string {
	var se *icebergrest.StatusError
	var netErr net.Error
	var qe *queryengine.Error
	pgErr, isPG := db.AsPGError(err)
	msg := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, connections.ErrDeniedNetwork):
		return codeDeniedNetwork
	case errors.Is(err, connections.ErrUnknownKind), errors.Is(err, queryengine.ErrKindNotRegistered):
		return codeProviderUnsupported
	case errors.Is(err, context.DeadlineExceeded):
		return codeTimeout
	case errors.As(err, &se):
		switch se.Status {
		case 401:
			return codeAuthFailed
		case 403:
			return codeForbidden
		case 404:
			return codeNotFound
		}
		return codeEngineUnavailable
	case errors.Is(err, connections.ErrNotFound):
		return codeNotFound
	case isPG && strings.HasPrefix(pgErr.Code, "28"):
		return codeAuthFailed
	case isPG && pgErr.Code == "3D000":
		return codeNotFound
	case errors.As(err, &qe):
		switch qe.Code {
		case queryengine.CodePermission, queryengine.CodeUserSignInRequired, queryengine.CodeUserTokenExpired,
			queryengine.CodeUserTokenClientMismatch, queryengine.CodeUserTokenUnsupported:
			return codeForbidden
		case queryengine.CodeNotFound:
			return codeNotFound
		case queryengine.CodeTimeout:
			return codeTimeout
		}
		if strings.Contains(msg, "authentication") || strings.Contains(msg, "password") || strings.Contains(msg, "access denied") {
			return codeAuthFailed
		}
		return codeEngineUnavailable
	case strings.Contains(msg, "x509") || strings.Contains(msg, "tls:") || strings.Contains(msg, "certificate"):
		return codeTLS
	case strings.Contains(msg, "password authentication failed"), strings.Contains(msg, "access denied for user"),
		strings.Contains(msg, "authentication failed"), strings.Contains(msg, "login failed"), strings.Contains(msg, "invalid_client"),
		strings.Contains(msg, "ora-01017"):
		return codeAuthFailed
	case errors.As(err, &netErr) && netErr.Timeout():
		return codeTimeout
	case errors.As(err, &netErr), strings.Contains(msg, "connection refused"), strings.Contains(msg, "no such host"),
		strings.Contains(msg, "no route to host"), strings.Contains(msg, "connect:"),
		strings.Contains(msg, "produced zero addresses"):
		return codeUnreachable
	}
	return codeInternal
}

// testBind is a federated engine a bind check runs through.
type testBind struct {
	engine  db.Engine
	cluster db.TrinoCluster
}

// connectionTest runs the checks the intents select on one connection's
// settings.
type connectionTest struct {
	h        *CatalogHandlers
	provider connections.Provider
	cfg      connections.Config
	// connName names a MySQL server's only native catalog.
	connName string
	metadata bool
	direct   bool
	binds    []testBind
	// warehouse is the catalog a catalog manager's bind check binds: the one
	// the catalog will be created with. Empty, the check binds the first of
	// catalogs, what the list_catalogs check listed (nil if it did not run).
	warehouse string
	catalogs  []connections.CatalogRef
	// catalogConfig is the catalog configuration a bind check binds with,
	// for types that declare a catalog schema; nil, their bind check is
	// skipped.
	catalogConfig map[string]string
}

func ptr[T any](v T) *T { return &v }

// run executes the checks in order and stops at the first failure.
func (t connectionTest) run(ctx context.Context) TestCatalogConnectionResult {
	start := time.Now()
	res := TestCatalogConnectionResult{Success: true, Checks: &[]ConnectionCheck{}}
	add := func(c ConnectionCheck, err error) bool {
		if err != nil {
			code := classifyTestError(err)
			t.h.logger.InfoContext(ctx, "connection test check failed", "check", c.Name, "code", code, "request_id", middleware.GetReqID(ctx), "err", err)
			c.Ok, c.ErrorCode = false, &code
			if res.Success {
				res.Success = false
				ec := TestCatalogConnectionResultErrorCode(code)
				msg := codeMessages[code]
				res.ErrorCode, res.ErrorMessage, res.Error = &ec, &msg, ptr(code+": "+msg)
			}
		} else {
			c.Ok = true // a skipped check did not fail
		}
		*res.Checks = append(*res.Checks, c)
		return err == nil
	}
	done := func() TestCatalogConnectionResult {
		res.LatencyMs = int(time.Since(start).Milliseconds())
		return res
	}

	if t.metadata {
		cctx, cancel := context.WithTimeout(ctx, checkTimeout)
		err := t.provider.Ping(cctx, t.cfg)
		cancel()
		if !add(ConnectionCheck{Name: "ping"}, err) {
			return done()
		}
		if slices.Contains(t.provider.Roles(), connections.RoleMetadata) {
			cats, err := t.listCatalogs(ctx)
			c := ConnectionCheck{Name: "list_catalogs"}
			if err == nil {
				c.Detail = ptr(fmt.Sprintf("%d catalogs", len(cats)))
			}
			if !add(c, err) {
				return done()
			}
			t.catalogs = cats
		}
	}
	if t.direct {
		c, err := t.directEngine(ctx)
		if !add(c, err) {
			return done()
		}
	}
	for _, b := range t.binds {
		if !add(t.bind(ctx, b)) {
			return done()
		}
	}
	return done()
}

func (t connectionTest) listCatalogs(ctx context.Context) ([]connections.CatalogRef, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	r, err := t.provider.OpenMetadata(ctx, t.cfg)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return r.ListCatalogs(ctx)
}

// bindSource is the source ref a bind check binds. A database's catalog
// reaches the connection's own database and needs none. A catalog manager
// (Iceberg family) exposes several catalogs and its projection needs one:
// the check binds the warehouse the catalog will be created with, or, when
// the caller gave none, the first catalog the connection lists.
func (t connectionTest) bindSource(ctx context.Context) (string, error) {
	if t.provider.Family() != connections.FamilyIceberg {
		return "", nil
	}
	if t.warehouse != "" {
		return t.warehouse, nil
	}
	cats := t.catalogs
	if cats == nil {
		var err error
		if cats, err = t.listCatalogs(ctx); err != nil {
			return "", fmt.Errorf("list catalogs to bind: %w", err)
		}
	}
	if len(cats) == 0 {
		return "", fmt.Errorf("%w: the connection lists no catalog to bind", connections.ErrNotFound)
	}
	return cats[0].Name, nil
}

// directEngine runs one trivial query through a transient engine instance
// of the provider's engine kind: never registered, closed after the check.
// A kind without an adapter yet is skipped.
func (t connectionTest) directEngine(ctx context.Context) (ConnectionCheck, error) {
	c := ConnectionCheck{Name: "direct_engine"}
	kind := t.provider.EngineKind()
	if !t.h.kinds.HasKind(kind) {
		c.Skipped, c.Detail = ptr(true), ptr("no "+kind+" engine adapter yet")
		return c, nil
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	eng, err := t.h.kinds.Transient(ctx, kind, t.cfg)
	if err != nil {
		return c, err
	}
	defer func() { _ = eng.Close() }()
	if err := eng.Ping(ctx); err != nil {
		return c, err
	}
	probe := "SELECT 1"
	if kind == "oracle" {
		probe = "SELECT 1 FROM dual"
	}
	if _, err := queryengine.CollectStrings(ctx, eng, queryengine.SessionSpec{ReadOnly: true, Tags: queryengine.Tags{Source: "connection-test"}}, probe, 1); err != nil {
		return c, err
	}
	if v, ok := queryengine.As[queryengine.Versioner](eng); ok {
		if version, err := v.Version(ctx); err == nil {
			c.Detail = &version
		}
	}
	return c, nil
}

// bind binds a short-lived catalog of the settings into the federated
// engine, lists its schemas through that engine, and always drops it. The
// drop never uses the request context. The check's detail names the source
// catalog it bound, when it bound one.
func (t connectionTest) bind(ctx context.Context, b testBind) (ConnectionCheck, error) {
	c := ConnectionCheck{Name: "bind:" + b.engine.Name}
	if t.catalogConfig == nil && len(connections.CatalogSchemaOf(t.provider)) > 0 {
		c.Skipped, c.Detail = ptr(true), ptr("no catalog configuration to bind with")
		return c, nil
	}
	source, err := t.bindSource(ctx)
	if err != nil {
		return c, err
	}
	if source != "" {
		c.Detail = &source
	}
	return c, t.bindInto(ctx, b, source)
}

func (t connectionTest) bindInto(ctx context.Context, b testBind, source string) error {
	suffix := make([]byte, 8)
	_, _ = rand.Read(suffix)
	name := bindtrino.EphemeralPrefix + hex.EncodeToString(suffix)
	proj, err := t.h.binder.Project(bindings.BindingSpec{EngineCatalog: name, SourceRef: source, Config: t.catalogConfig}, t.cfg)
	if err != nil {
		return err
	}
	ref := bindings.EngineRef{ID: b.engine.ID, ClusterID: b.cluster.ID}
	defer func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ephemeralDropTime)
		defer cancel()
		if err := t.h.binder.DropEphemeral(dctx, t.h.ephemeralStore(), ref, name); err != nil {
			t.h.logger.WarnContext(dctx, "drop test catalog; the sweeper will retry", "catalog", name, "err", err)
		}
	}()
	bctx, cancel := context.WithTimeout(ctx, bindCheckTimeout)
	defer cancel()
	if err := t.h.binder.CreateEphemeral(bctx, t.h.ephemeralStore(), ref, proj, ephemeralTTL); err != nil {
		return err
	}
	eng, err := t.h.engines.Get(bctx, b.engine.ID)
	if err != nil {
		return err
	}
	target, err := eng.Dialect().QualifiedName(name)
	if err != nil {
		return err
	}
	spec := queryengine.SessionSpec{Tags: queryengine.Tags{Source: "connection-test", RequestID: middleware.GetReqID(ctx)}}
	_, err = queryengine.CollectStrings(bctx, eng, spec, "SHOW SCHEMAS FROM "+target, 10000)
	return err
}

// plan turns intents into checks. With no intents: the provider's roles,
// and a bind check on the default Trino engine for a database the binder
// supports. A bind: intent names an engine id the caller may bind into;
// anything else is reported as not found.
func (h *CatalogHandlers) planTest(ctx context.Context, p authz.Principal, provider connections.Provider, cfg connections.Config, connName string, intents *[]string) (connectionTest, *string, error) {
	t := connectionTest{h: h, provider: provider, cfg: cfg, connName: connName}
	roles := provider.Roles()
	if intents == nil || len(*intents) == 0 {
		t.metadata = true
		t.direct = slices.Contains(roles, connections.RoleDirect)
		// A bind check needs both a registry-declared Trino mapping and a
		// binder that can actually project the kind: a binder without
		// providers supports nothing.
		bindable := h.binder != nil && connections.TrinoBindable(provider) && len(h.binder.Supports()[provider.Kind()]) > 0
		if (provider.Family() == connections.FamilyDatabase || provider.Family() == connections.FamilyMetastore) && bindable {
			if cluster, err := h.topology.DefaultCluster(ctx); err == nil && cluster.EngineID.Valid {
				if eng, err := h.topology.Engine(ctx, cluster.EngineID); err == nil && eng.Enabled {
					t.binds = append(t.binds, testBind{engine: eng, cluster: cluster})
				}
			}
		}
		return t, nil, nil
	}
	for _, in := range *intents {
		switch {
		case in == "metadata":
			t.metadata = true
		case in == "direct_engine":
			t.direct = true
		case strings.HasPrefix(in, "bind:"):
			var id db.UUID
			if err := id.Scan(strings.TrimPrefix(in, "bind:")); err != nil {
				return t, ptr("engine not found"), nil
			}
			eng, _, err := h.authz().Engine(ctx, p, id, authz.ActWrite)
			if errors.Is(err, authz.ErrNotFound) || errors.Is(err, authz.ErrForbidden) {
				return t, ptr("engine not found"), nil
			}
			if err != nil {
				return t, nil, err
			}
			cluster, err := h.topology.ClusterOfEngine(ctx, eng.ID)
			if err != nil || h.binder == nil || eng.Kind != h.binder.EngineKind() {
				return t, ptr("engine not found"), nil
			}
			t.binds = append(t.binds, testBind{engine: eng, cluster: cluster})
		default:
			return t, ptr("unknown intent " + in), nil
		}
	}
	return t, nil, nil
}

// testLimit allows each user testLimitPerMinute connection tests per
// minute: the endpoint takes credentials and dials out from Baleia.
const testLimitPerMinute = 10

type testLimiter struct {
	mu      sync.Mutex
	windows map[string]testWindow
}

type testWindow struct {
	start time.Time
	n     int
}

func newTestLimiter() *testLimiter {
	return &testLimiter{windows: map[string]testWindow{}}
}

// allow counts one test of user in the current minute.
func (l *testLimiter) allow(user string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.windows[user]
	if now.Sub(w.start) >= time.Minute {
		w = testWindow{start: now}
	}
	if w.n >= testLimitPerMinute {
		return false
	}
	w.n++
	l.windows[user] = w
	return true
}

// TestConnectionDraft — POST /catalog-connections/test (#12): the checks on
// settings not saved yet. Nothing is persisted.
func (h *CatalogHandlers) TestConnectionDraft(ctx context.Context, request TestConnectionDraftRequestObject) (TestConnectionDraftResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return TestConnectionDraft401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	// Testing an unsaved connection dials a user-supplied host, so it needs
	// the same gate as creating one (#610).
	if !h.mayManageConnections(p) {
		return TestConnectionDraft403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "only admins may test connections"}}, nil
	}
	if !h.connectionTests.allow(p.UserID.String(), time.Now()) {
		return TestConnectionDraft429JSONResponse{Code: ErrorCodeRateLimited, Message: "too many connection tests; try again in a minute"}, nil
	}
	if request.Body == nil {
		return TestConnectionDraft422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "missing body")}, nil
	}
	// The draft is a create payload; its id only seals nothing.
	raw, err := json.Marshal(request.Body)
	if err != nil {
		return nil, err
	}
	var draft CreateCatalogConnectionRequest
	if err := json.Unmarshal(raw, &draft); err != nil {
		return nil, err
	}
	cfg, err := h.createConfig(db.UUID{Bytes: uuid.New(), Valid: true}, &draft)
	var ce *configError
	if errors.As(err, &ce) {
		return TestConnectionDraft422JSONResponse{UnprocessableEntityJSONResponse: ce.response()}, nil
	}
	if err != nil {
		return nil, err
	}
	provider, err := h.connections.Get(cfg.Kind)
	if err != nil {
		return TestConnectionDraft422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(codeProviderUnsupported, "unknown connection type")}, nil
	}
	t, refused, err := h.planTest(ctx, p, provider, cfg, draft.Name, request.Body.Intents)
	if err != nil {
		return nil, err
	}
	if w := request.Body.Warehouse; w != nil {
		t.warehouse = strings.TrimSpace(*w)
	}
	if request.Body.CatalogConfig != nil {
		values, err := catalogConfig(provider, request.Body.CatalogConfig)
		if errors.As(err, &ce) {
			return TestConnectionDraft422JSONResponse{UnprocessableEntityJSONResponse: ce.response()}, nil
		}
		if err != nil {
			return nil, err
		}
		t.catalogConfig = values
	}
	if refused != nil {
		if strings.HasPrefix(*refused, "unknown intent") {
			return TestConnectionDraft422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, *refused)}, nil
		}
		return TestConnectionDraft404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: *refused}}, nil
	}
	return TestConnectionDraft200JSONResponse(t.run(ctx)), nil
}

// ephemeralStore returns the registry write surface of a connection test:
// GORM when the store is configured, sqlc otherwise (#771).
func (h *core) ephemeralStore() bindtrino.EphemeralStore {
	if h.store != nil {
		return repo.New(h.store)
	}
	return h.queries
}
