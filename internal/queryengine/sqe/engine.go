// Package sqe is the engine of SQE, an experimental federated engine that
// speaks Arrow Flight SQL (docs/adr/0032). One gRPC connection serves every
// user: the bearer token goes on each call, with a signed catalog scope, and is
// never kept on the engine.
package sqe

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/maltzsama/baleia/internal/connections"
	flightconn "github.com/maltzsama/baleia/internal/connections/flightsql"
	sqeconn "github.com/maltzsama/baleia/internal/connections/sqe"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/sqescope"
)

// Kind is the registered engine kind.
const Kind = "sqe"

const pingTimeout = 30 * time.Second

// cancelTimeout bounds telling the server to cancel, which the caller of the
// statement waits for.
const cancelTimeout = 5 * time.Second

// Spec is the kind's entry for a queryengine.Registry. Without a signer no
// engine is built; logger nil discards.
func Spec(dl queryengine.Dialect, signer *sqescope.Signer, logger *slog.Logger) queryengine.KindSpec {
	return queryengine.KindSpec{
		Name: Kind, Class: queryengine.ClassFederated, SessionMove: sessionMove,
		Factory: newEngine(dl, signer, cmp.Or(logger, slog.New(slog.DiscardHandler))),
	}
}

func newEngine(dl queryengine.Dialect, signer *sqescope.Signer, logger *slog.Logger) queryengine.Factory {
	return func(ctx context.Context, row queryengine.EngineRow, cfg connections.Config, d *connections.Dialer) (queryengine.Engine, error) {
		// Under any other mode the Manager may fill a session with the
		// connection account's token.
		if row.IdentityMode != queryengine.IdentityPerUser {
			return nil, queryengine.NewError(queryengine.CodeUnavailable, Kind, "", "an sqe engine runs only with per-user identity")
		}
		if signer == nil {
			return nil, queryengine.NewError(queryengine.CodeUnavailable, Kind, "", "an sqe engine needs "+sqescope.Setting)
		}
		if cfg.Value("host") == "" || cfg.Value("port") == "" {
			return nil, queryengine.NewError(queryengine.CodeUnavailable, Kind, "", "connection needs a host and a port")
		}
		tlsConfig := sqeconn.TLSConfig(cfg)
		if tlsConfig == nil {
			// The administrator may accept this risk (ADR 0032).
			logger.WarnContext(ctx, "sqe engine without TLS: users' access tokens cross the network unencrypted", "engine_id", row.ID)
		}
		client, err := flightconn.Dial(ctx, d, net.JoinHostPort(cfg.Value("host"), cfg.Value("port")), tlsConfig)
		if err != nil {
			return nil, mapError(err)
		}
		return &Engine{
			dialect: dl, id: row.ID, client: client, signer: signer, gate: newScopeGate(),
			logger: logger, cancelTimeout: cancelTimeout,
		}, nil
	}
}

// Engine is an SQE coordinator.
type Engine struct {
	dialect queryengine.Dialect
	id      string
	client  *flightsql.Client
	signer  *sqescope.Signer
	gate    *scopeGate
	logger  *slog.Logger

	cancelTimeout time.Duration
}

func (e *Engine) ID() string                   { return e.id }
func (e *Engine) Kind() string                 { return Kind }
func (e *Engine) Class() queryengine.Class     { return queryengine.ClassFederated }
func (e *Engine) Dialect() queryengine.Dialect { return e.dialect }
func (e *Engine) Close() error                 { return e.client.Close() }

// Capabilities declares only what this adapter does today.
func (e *Engine) Capabilities() queryengine.Capabilities {
	return queryengine.Capabilities{
		Dialect:       dialect.SQE,
		IdentityModes: []string{queryengine.IdentityPerUser},
		// The scope says read_only, and every session passes the check that
		// the server applies it.
		ReadOnly:         queryengine.ReadOnlyEnforced,
		CancelScope:      queryengine.CancelInProcess,
		SupportsCancel:   true,
		MultipleCatalogs: true,
		NamespaceDepth:   1,
		SessionSchema:    true,
		SupportsExplain:  true,
		// Iceberg tables, the only ones SQE's catalogs have here.
		SupportsTimeTravel: true,
		ArrowNative:        true,
		IdentifierCase:     "preserve",
	}
}

// Ping fails while the server is unreachable.
func (e *Engine) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	return mapError(sqeconn.Probe(ctx, e.client))
}

// Cancel by handle is unsupported: a statement is cancelled by its context.
func (e *Engine) Cancel(context.Context, queryengine.QueryHandle) error {
	return queryengine.ErrCancelUnsupported
}

// Introspector lists nothing: a listing needs a user's token, which these
// calls do not carry.
func (e *Engine) Introspector() queryengine.Introspector { return introspector{} }

var errNoMetadata = fmt.Errorf("%w: sqe metadata needs a user's own token", connections.ErrUnsupported)

type introspector struct{}

func (introspector) ListCatalogs(context.Context) ([]string, error) { return nil, errNoMetadata }

func (introspector) ListSchemas(context.Context, string) ([][]string, error) {
	return nil, errNoMetadata
}

func (introspector) ListTables(context.Context, string, []string) ([]connections.TableRef, error) {
	return nil, errNoMetadata
}

func (introspector) DescribeTable(context.Context, connections.TableRef) (*connections.TableMeta, error) {
	return nil, errNoMetadata
}
