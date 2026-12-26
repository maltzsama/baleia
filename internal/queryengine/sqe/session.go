package sqe

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/maltzsama/baleia/internal/queryengine"
	flightengine "github.com/maltzsama/baleia/internal/queryengine/flightsql"
	"github.com/maltzsama/baleia/internal/sqescope"
	"google.golang.org/grpc/metadata"
)

// scopeHeader carries the signed catalog scope; SQE wants one on every call.
const scopeHeader = "x-sqe-catalog-scope"

// session sends statements as they are, each with the user's current token and
// the workspace's current catalog scope.
type session struct {
	engine  *Engine
	token   func(context.Context) (string, error)
	timeout time.Duration
	// source, when set, replaces allowed before each statement.
	allowed  []string
	source   func(context.Context) ([]string, error)
	readOnly bool
}

// OpenSession refuses a spec without a token or a catalog scope, whatever the
// caller checked. An empty scope is valid and reaches nothing.
func (e *Engine) OpenSession(_ context.Context, spec queryengine.SessionSpec) (queryengine.Session, error) {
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
	return &session{
		engine: e, token: token, timeout: spec.Timeout,
		allowed: spec.AllowedCatalogs, source: spec.AllowedCatalogsSource, readOnly: spec.ReadOnly,
	}, nil
}

func (s *session) Close() error { return nil }

// Execute runs one statement; all of its calls carry the same token and list of
// catalogs, each in a scope of its own because a scope expires before a large
// result is read.
func (s *session) Execute(ctx context.Context, sql string, cb queryengine.Callbacks, sink queryengine.RecordSink) error {
	if s.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.timeout)
		defer cancel()
	}
	token, err := s.token(ctx)
	if err != nil {
		return err
	}
	if token == "" {
		return queryengine.NewUserTokenError(queryengine.CodeUserSignInRequired, Kind)
	}
	catalogs, err := s.catalogs(ctx)
	if err != nil {
		return err
	}
	return s.engine.statement(token, s.engine.signing(token, catalogs, s.readOnly)).Stream(ctx, sql, cb, sink)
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
		MapError: func(err error) error { return redact(mapError(err), secrets...) },
	}
}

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
