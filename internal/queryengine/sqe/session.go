package sqe

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/maltzsama/baleia/internal/queryengine"
	flightengine "github.com/maltzsama/baleia/internal/queryengine/flightsql"
	"google.golang.org/grpc/metadata"
)

// session sends statements as they are, each with the user's current token.
type session struct {
	engine  *Engine
	token   func(context.Context) (string, error)
	timeout time.Duration
}

// OpenSession refuses a spec without a token, whatever the caller checked.
func (e *Engine) OpenSession(_ context.Context, spec queryengine.SessionSpec) (queryengine.Session, error) {
	if spec.CatalogToken == "" {
		return nil, queryengine.NewUserTokenError(queryengine.CodeUserSignInRequired, Kind)
	}
	token := spec.CatalogTokenSource
	if token == nil {
		token = func(context.Context) (string, error) { return spec.CatalogToken, nil }
	}
	return &session{engine: e, token: token, timeout: spec.Timeout}, nil
}

func (s *session) Close() error { return nil }

// Execute runs one statement; all of its calls carry the same token.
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
	auth := metadata.Pairs("authorization", "Bearer "+token)
	return flightengine.Statement{
		Client:   s.engine.client,
		EngineID: s.engine.id,
		Outgoing: func(ctx context.Context) context.Context { return metadata.NewOutgoingContext(ctx, auth) },
		MapError: func(err error) error { return redact(mapError(err), token) },
	}.Stream(ctx, sql, cb, sink)
}

// redact takes the token out of an engine error: a server may echo the header,
// or a part of the token, in what it says.
func redact(err error, token string) error {
	var e *queryengine.Error
	if !errors.As(err, &e) {
		return err
	}
	e.Message = strings.ReplaceAll(e.Message, token, "[redacted]")
	for part := range strings.SplitSeq(token, ".") {
		// Shorter pieces are not secrets and would blank ordinary words.
		if len(part) >= 16 {
			e.Message = strings.ReplaceAll(e.Message, part, "[redacted]")
		}
	}
	return err
}
