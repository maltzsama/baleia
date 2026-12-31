package api

import (
	"cmp"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/audit"
	bindtrino "github.com/maltzsama/baleia/internal/bindings/trino"
	"github.com/maltzsama/baleia/internal/catalogs/topology"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/content"
	"github.com/maltzsama/baleia/internal/content/history"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	identityldap "github.com/maltzsama/baleia/internal/identity/ldap"
	"github.com/maltzsama/baleia/internal/metadata/browse"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	wsaccess "github.com/maltzsama/baleia/internal/workspaces/access"
	"go.temporal.io/sdk/client"
	"gorm.io/gorm"
)

// handlerFields are the dependencies a test sets. Tests build handlers only
// through testAPI, so splitting the handlers by domain (#365) changes
// this file, not every fixture.
type handlerFields struct {
	queries        db.Querier
	store          *gorm.DB
	tx             txRunner
	schema         schemaVersioner
	settings       Settings
	keyring        *crypto.Keyring
	temporalClient client.Client
	catalogCache   cacheStore[[]workspaceCatalogEntry]
	versionCache   cacheStore[engineProbe]
	attentionCache cacheStore[[]AttentionItem]
	connections    *connections.Registry
	engines        engineSource
	kinds          engineKinds
	dialects       *dialect.Registry
	binder         *bindtrino.Binder
	audit          audit.Recorder
	dialer         *connections.Dialer
}

// testAPI builds handlers from the fields a test sets; the rest stay zero.
func testAPI(f handlerFields) *API {
	c := &core{
		logger:         discardLogger,
		versionCache:   f.versionCache,
		queries:        f.queries,
		store:          f.store,
		tx:             f.tx,
		settings:       f.settings,
		keyring:        f.keyring,
		temporalClient: f.temporalClient,
		catalogCache:   f.catalogCache,
		connections:    f.connections,
		engines:        f.engines,
		kinds:          f.kinds,
		dialects:       f.dialects,
		audit:          f.audit,
		dialer:         cmp.Or(f.dialer, &connections.Dialer{Timeout: 10 * time.Second}),
	}
	c.history = history.New(c.queries)
	if c.store != nil {
		contentStore := repo.New(c.store)
		contentStore.SetDataPoliciesExternal(func() bool { return c.settings.DataPolicy.External })
		c.queries = contentStore
		c.content = content.New(contentStore, contentStore.TxContent)
		c.history = history.New(contentStore)
	}
	c.spaces = spacesOver(c, c.queries)
	c.access = wsaccess.New(c.queries)
	if c.store != nil {
		r := repo.New(c.store)
		r.SetDataPoliciesExternal(func() bool { return c.settings.DataPolicy.External })
		c.browse = browse.New(r)
		c.access = wsaccess.New(r)
		c.topology = topology.New(r)
	} else {
		c.browse = browse.New(c.queries)
		c.topology = topology.New(c.queries)
	}
	h := &API{
		core:              c,
		OpsHandlers:       newOpsHandlers(c, f.schema),
		AgentHandlers:     newAgentHandlers(c, nil, nil, f.dialer),
		SemanticHandlers:  newSemanticHandlers(c),
		QueryHandlers:     newQueryHandlers(c, nil),
		CatalogHandlers:   newCatalogHandlers(c, f.binder),
		WorkspaceHandlers: newWorkspaceHandlers(c),
		AuthHandlers:      newAuthHandlers(c),
	}
	h.contexts = contextReaderSet{h.CatalogHandlers, h.QueryHandlers, h.SemanticHandlers}
	h.DataPolicyHandlers = newDataPolicyHandlers(c, nil)
	h.attentionCache = f.attentionCache
	return h
}

// addDefaultSpace creates the default space a workspace always has. Fixtures
// that create a workspace through the store need it because ADR 0020 removed
// the trigger that used to create it.
func addDefaultSpace(t *testing.T, gdb *gorm.DB, workspaceID any) {
	t.Helper()
	var ws model.UUID
	switch v := workspaceID.(type) {
	case model.UUID:
		ws = v
	case db.UUID:
		ws = model.UUID(repo.UUIDString(v))
	case string:
		ws = model.UUID(v)
	default:
		t.Fatalf("add default space: unsupported workspace id %T", workspaceID)
	}
	space := model.Space{
		ID: model.UUID(repo.NewUUID()), WorkspaceID: ws, Name: "General",
		Visibility: "workspace", DefaultRole: "editor", IsDefault: true, Slug: "general",
	}
	if err := gdb.Create(&space).Error; err != nil {
		t.Fatalf("add default space: %v", err)
	}
}

// directoryFunc and proberFunc adapt a test function to the auth seams.
type directoryFunc func(ctx context.Context, cfg identityldap.Config, username, password string) (*identityldap.User, error)

func (f directoryFunc) Authenticate(ctx context.Context, cfg identityldap.Config, username, password string) (*identityldap.User, error) {
	return f(ctx, cfg, username, password)
}

type proberFunc func(ctx context.Context, cfg providerConfig, testUsername string) IdentityProviderTestResult

func (f proberFunc) Probe(ctx context.Context, cfg providerConfig, testUsername string) IdentityProviderTestResult {
	return f(ctx, cfg, testUsername)
}

// scheduleFunc and engineStatusFunc adapt a test function to the status probes.
type scheduleFunc func(ctx context.Context, id string) (SystemStatusItemStatus, string)

func (f scheduleFunc) DescribeSchedule(ctx context.Context, id string) (SystemStatusItemStatus, string) {
	return f(ctx, id)
}

type engineStatusFunc func(ctx context.Context, e db.Engine) (SystemStatusItemStatus, string)

func (f engineStatusFunc) ProbeEngine(ctx context.Context, e db.Engine) (SystemStatusItemStatus, string) {
	return f(ctx, e)
}

// discardLogger is the logger of tests that do not read the log.
var discardLogger = slog.New(slog.DiscardHandler)
