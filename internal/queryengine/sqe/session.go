package sqe

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/maltzsama/baleia/internal/queryengine"
	flightengine "github.com/maltzsama/baleia/internal/queryengine/flightsql"
	"github.com/maltzsama/baleia/internal/sqescope"
	"github.com/maltzsama/baleia/internal/sqesql"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// scopeHeader carries the signed catalog scope; SQE wants one on every call.
const scopeHeader = "x-sqe-catalog-scope"

// session sends the user's statements with their short names completed, each
// with the user's current token and the workspace's current catalog scope.
type session struct {
	engine  *Engine
	token   func(context.Context) (string, error)
	timeout time.Duration
	// source, when set, replaces allowed before each statement.
	allowed  []string
	source   func(context.Context) ([]string, error)
	readOnly bool
	// catalog and schema complete short names; they start as the target's, and
	// USE and SET CATALOG change them.
	catalog string
	schema  []string
}

// OpenSession refuses a spec without a token or a catalog scope, whatever the
// caller checked, and a server that does not apply the scope to the token's
// client. An empty scope is valid and reaches nothing.
func (e *Engine) OpenSession(ctx context.Context, spec queryengine.SessionSpec) (queryengine.Session, error) {
	if spec.CatalogToken == "" {
		return nil, queryengine.NewUserTokenError(queryengine.CodeUserSignInRequired, Kind)
	}
	if spec.AllowedCatalogs == nil && spec.AllowedCatalogsSource == nil {
		return nil, queryengine.NewError(queryengine.CodeScopeMissing, Kind, "", "an sqe session needs a catalog scope")
	}
	token := spec.CatalogTokenSource
	if token == nil {
		token = func(context.Context) (string, error) { return spec.CatalogToken, nil }
	}
	s := &session{
		engine: e, token: token, timeout: spec.Timeout,
		allowed: spec.AllowedCatalogs, source: spec.AllowedCatalogsSource, readOnly: spec.ReadOnly,
		catalog: spec.Catalog, schema: slices.Clone(spec.Schema),
	}
	ctx, cancel := s.deadline(ctx)
	defer cancel()
	if _, _, err := s.admit(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *session) Close() error { return nil }

// Location is what completes the next statement's short names.
func (s *session) Location() (catalog, schema string, ok bool) {
	return s.catalog, strings.Join(s.schema, "."), true
}

// sharedRefusals say why a statement that changes what SQE keeps per token is
// not sent (ADR 0032).
var sharedRefusals = map[sqesql.Shared]string{
	sqesql.Transaction: "each statement commits on its own, so there are no transactions here",
	sqesql.WriteBranch: "SQE keeps the write branch for your sign-in, so SET or RESET WRITE_BRANCH in one tab " +
		"would change where the others write; it is not sent",
	sqesql.SnapshotProperties: "SQE keeps the snapshot properties for your sign-in, so SET or RESET SNAPSHOT_PROPERTIES " +
		"in one tab would change what the others write; it is not sent",
}

// Execute runs one statement; all of its calls carry the same token and list of
// catalogs, each in a scope of its own because a scope expires before a large
// result is read.
func (s *session) Execute(ctx context.Context, sql string, cb queryengine.Callbacks, sink queryengine.RecordSink) error {
	a := sqesql.Analyze(sql)
	if why, refused := sharedRefusals[a.Shared]; refused {
		return queryengine.NewError(queryengine.CodeNotSupported, Kind, "", why)
	}
	ctx, cancel := s.deadline(ctx)
	defer cancel()
	token, catalogs, err := s.admit(ctx)
	if err != nil {
		return err
	}
	if a.Form == "USE" || a.Form == "SET CATALOG" {
		return s.use(a.Switch, catalogs, cb, sink)
	}
	text, err := s.complete(sql, a, catalogs)
	if err != nil {
		return err
	}
	st := s.engine.statement(token, s.engine.signing(token, catalogs, s.readOnly))
	st.Abandon = s.engine.canceller(st.Outgoing)
	return st.Stream(ctx, text, cb, sink)
}

// use applies a USE or SET CATALOG to this session alone. It is never sent:
// SQE would keep it for every session of the token (ADR 0032).
func (s *session) use(to *sqesql.Switch, scope []string, cb queryengine.Callbacks, sink queryengine.RecordSink) error {
	if to == nil {
		return refusedName("cannot read this statement, so it is not sent; " +
			"write USE schema, USE catalog.schema or SET CATALOG catalog")
	}
	if to.Catalog != "" && !slices.Contains(scope, to.Catalog) {
		return unknownCatalog(to.Catalog)
	}
	if cb.OnStart != nil {
		cb.OnStart(queryengine.QueryHandle{EngineID: s.engine.id})
	}
	if err := sink.Begin(arrow.NewSchema(nil, nil)); err != nil {
		return err
	}
	if err := sink.End(queryengine.Stats{}); err != nil {
		return err
	}
	if to.Catalog != "" {
		s.catalog = to.Catalog
	}
	if to.Schema != "" {
		s.schema = []string{to.Schema}
	}
	return nil
}

// sessionMove reads a statement as Execute does, for who asks later where the
// session of a run ended.
func sessionMove(statement string) (catalog, schema string) {
	if to := sqesql.Analyze(statement).Switch; to != nil {
		return to.Catalog, to.Schema
	}
	return "", ""
}

// canceller tells SQE to cancel a statement that this side gave up on, with
// the credentials of outgoing: the statement's token and a new scope. One that
// SQE ended or finished needs no cancel. Best effort.
func (e *Engine) canceller(outgoing func(context.Context) (context.Context, error)) func(context.Context, *flight.FlightInfo, bool) {
	return func(ctx context.Context, info *flight.FlightInfo, refused bool) {
		if !refused && !ended(ctx) {
			return
		}
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.cancelTimeout)
		defer cancel()
		out, err := outgoing(cctx)
		if err == nil {
			// SQE does not know CancelFlightInfo (ADR 0032).
			_, err = e.client.CancelQuery(out, info) //nolint:staticcheck // SA1019: the replacement is CancelFlightInfo.
		}
		if err != nil {
			// The code alone: the message may echo a header.
			e.logger.DebugContext(cctx, "sqe did not cancel a statement", "engine_id", e.id, "code", status.Code(err).String())
		}
	}
}

// ended reports that ctx was cancelled or its deadline passed. The server can
// end a stream for the deadline before ctx says so.
func ended(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	return ctx.Err() != nil || ok && !time.Now().Before(deadline)
}

// deadline bounds ctx by the statement's timeout.
func (s *session) deadline(ctx context.Context) (context.Context, context.CancelFunc) {
	if s.timeout > 0 {
		return context.WithTimeout(ctx, s.timeout)
	}
	return ctx, func() {}
}

// admit reads the token and the catalogs of one statement and passes them
// through the scope gate.
func (s *session) admit(ctx context.Context) (token string, catalogs []string, err error) {
	if token, err = s.token(ctx); err != nil {
		return "", nil, err
	}
	if token == "" {
		return "", nil, queryengine.NewUserTokenError(queryengine.CodeUserSignInRequired, Kind)
	}
	if catalogs, err = s.catalogs(ctx); err != nil {
		return "", nil, err
	}
	return token, catalogs, s.engine.requireScope(ctx, token, catalogs)
}

// signing signs a new scope each time it is called.
func (e *Engine) signing(token string, catalogs []string, readOnly bool) func() (string, error) {
	return func() (string, error) { return e.signer.Sign(token, catalogs, readOnly) }
}

// statement is how one statement reaches the server with token and the scope of
// sign. A nil sign sends no scope: only CheckScope may pass it, to see the
// server refuse the call.
func (e *Engine) statement(token string, sign func() (string, error)) flightengine.Statement {
	secrets := []string{token}
	// The metadata of the latest call. Each call has its own, as gRPC may
	// still write that of a stream that ended.
	last := &answer{}
	return flightengine.Statement{
		Client:   e.client,
		EngineID: e.id,
		Outgoing: func(ctx context.Context) (context.Context, error) {
			headers := metadata.Pairs("authorization", "Bearer "+token)
			if sign != nil {
				scope, err := sign()
				switch {
				case errors.Is(err, sqescope.ErrUserToken):
					return nil, queryengine.NewUserTokenError(queryengine.CodeUserTokenUnsupported, Kind)
				case err != nil:
					return nil, err
				}
				secrets = append(secrets, scope)
				headers.Set(scopeHeader, scope)
			}
			return metadata.NewOutgoingContext(ctx, headers), nil
		},
		CallOptions: func() []grpc.CallOption {
			last = &answer{}
			return []grpc.CallOption{grpc.Header(&last.header), grpc.Trailer(&last.trailer)}
		},
		MapError: func(err error) error {
			// The trailers first: a server that answers with an error alone
			// sends everything there.
			mapped := redact(mapError(err, last.trailer, last.header), secrets...)
			if queryengine.CodeOf(mapped) == queryengine.CodeWorkerLost {
				// The message the user sees leaves the worker's address out.
				lost := redact(queryengine.NewError(queryengine.CodeWorkerLost, Kind, "", redactStorage(status.Convert(err).Message())), secrets...)
				e.logger.Warn("sqe lost a worker", "engine_id", e.id, "error", lost)
			}
			return mapped
		},
	}
}

// answer is what a server's metadata says of one call.
type answer struct{ header, trailer metadata.MD }

// catalogs is the scope of one statement.
func (s *session) catalogs(ctx context.Context) ([]string, error) {
	if s.source == nil {
		return s.allowed, nil
	}
	catalogs, err := s.source(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the catalog scope: %w", err)
	}
	return catalogs, nil
}

// redact takes the token and the scopes out of an engine error: a server may
// echo a header, or a part of one, in what it says.
func redact(err error, secrets ...string) error {
	var e *queryengine.Error
	if !errors.As(err, &e) {
		return err
	}
	for _, secret := range secrets {
		e.Message = strings.ReplaceAll(e.Message, secret, "[redacted]")
		for part := range strings.SplitSeq(secret, ".") {
			// Shorter pieces are not secrets and would blank ordinary words.
			if len(part) >= 16 {
				e.Message = strings.ReplaceAll(e.Message, part, "[redacted]")
			}
		}
	}
	return err
}
