package api

import (
	"context"
	"log/slog"
	"testing"

	bindtrino "github.com/maltzsama/baleia/internal/bindings/trino"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/providers"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/fake"
	qtrino "github.com/maltzsama/baleia/internal/queryengine/trino"
	"github.com/maltzsama/baleia/internal/trino"
)

// fixedEngines serves one engine for every lookup.
type fixedEngines struct{ e queryengine.Engine }

func (f fixedEngines) Get(context.Context, db.UUID) (queryengine.Engine, error) { return f.e, nil }
func (f fixedEngines) DefaultTrino(context.Context) (queryengine.Engine, error) { return f.e, nil }

// trinoBackends points the default engine and the catalog DDL at a (fake)
// coordinator, as the wiring site does with the real one.
func trinoBackends(url string) (engineSource, *bindtrino.Binder) {
	d, err := connections.NewDialer(connections.DialerOptions{})
	if err != nil {
		panic(err)
	}
	eng := queryengine.Guard(qtrino.New("test-trino", url, "baleia", "baleia_admin", d, dialect.NewRegistry().MustGet(dialect.Trino)), false)
	reg, err := providers.New(d)
	if err != nil {
		panic(err)
	}
	return fixedEngines{eng}, bindtrino.New(slog.New(slog.DiscardHandler), trino.NewWithHTTPClient(url, "baleia_admin", d.HTTPClient(0)), nil).WithProviders(reg)
}

// testEngines is a Trino engine whose coordinator is never reached.
func testEngines() engineSource {
	e, _ := trinoBackends("http://127.0.0.1:1")
	return e
}

// registryKinds adapts a kind registry to engineKinds, dialing through d, as
// the engine manager does in production.
type registryKinds struct {
	r *queryengine.Registry
	d *connections.Dialer
}

func (k registryKinds) HasKind(kind string) bool { return k.r.Has(kind) }

func (k registryKinds) SessionMove(kind string) queryengine.SessionMove { return k.r.SessionMove(kind) }

func (k registryKinds) Transient(ctx context.Context, kind string, cfg connections.Config) (queryengine.Engine, error) {
	return k.r.Transient(ctx, kind, cfg, k.d)
}

// testKinds knows the fake and Trino kinds, the adapters the api tests link
// (before #364 their init() registered them as a side effect of the import).
func testKinds(t *testing.T, d *connections.Dialer) engineKinds {
	t.Helper()
	r, err := queryengine.NewRegistry(fake.Spec(), qtrino.Spec(dialect.NewRegistry().MustGet(dialect.Trino), nil))
	if err != nil {
		t.Fatal(err)
	}
	return registryKinds{r: r, d: d}
}

// directTx runs fn on q without a transaction: the fixtures' fake queriers
// have no database to open one on.
type directTx struct{ q db.Querier }

func (t directTx) InTx(_ context.Context, fn func(db.Querier) error) error { return fn(t.q) }
