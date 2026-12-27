package sqe

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/maltzsama/baleia/internal/queryengine"
	"google.golang.org/grpc/codes"
)

// ScopeVerdict says whether a server applies the catalog scope (ADR 0032).
type ScopeVerdict int

// The zero value is not checked, so a forgotten verdict never means safe.
const (
	ScopeNotChecked ScopeVerdict = iota
	ScopeApplied
	ScopeNotApplied
)

// scopeCheckTimeout bounds the whole check, however many catalogs it tries.
const scopeCheckTimeout = 30 * time.Second

// CheckScope asks the server, with a user's token, whether it applies the scope
// to that user. The error is nil only for ScopeApplied. It does not depend on
// what the user may read: a catalog without grants answers with no rows.
func (e *Engine) CheckScope(ctx context.Context, token string, catalogs []string) (ScopeVerdict, error) {
	// An empty token would also make redaction blank the whole message.
	if token == "" {
		return ScopeNotChecked, queryengine.NewUserTokenError(queryengine.CodeUserSignInRequired, Kind)
	}
	ctx, cancel := context.WithTimeout(ctx, scopeCheckTimeout)
	defer cancel()

	switch _, err := e.probe(ctx, token, "SELECT 1", nil); {
	case err == nil:
		return ScopeNotApplied, notApplied("the server answered a call without a catalog scope")
	// The status alone: the refusal of the server's door has no code of SQE,
	// and no other code may decide it.
	case !answered(err, codes.PermissionDenied, codes.Unauthenticated):
		return ScopeNotChecked, fmt.Errorf("check the catalog scope: %w", err)
	}
	// An expired token is refused too, so only a listed call that succeeds
	// shows that the refusal was about the scope.
	unchecked := fmt.Errorf("check the catalog scope: %w", queryengine.ErrNothingToCheck)
	for _, catalog := range catalogs {
		name, err := e.dialect.QuoteIdent(catalog)
		if err != nil {
			return ScopeNotChecked, fmt.Errorf("check the catalog scope: %w", err)
		}
		// Not SHOW SCHEMAS or SHOW CATALOGS: SQE can answer them from the
		// scope itself or from another catalog.
		sql := e.dialect.PreviewSQL(name+".information_schema.schemata", 1)
		_, err = e.probe(ctx, token, sql, e.signing(token, []string{catalog}, true))
		// The server lacks this catalog, or it is broken: another one can tell.
		if answered(err, codes.NotFound, codes.Internal) {
			unchecked = fmt.Errorf("check the catalog scope: %w: %w", queryengine.ErrNothingToCheck, err)
			continue
		}
		if err != nil {
			return ScopeNotChecked, fmt.Errorf("check the catalog scope: %w", err)
		}
		planned, err := e.probe(ctx, token, sql, e.signing(token, nil, true))
		switch {
		case err == nil:
			return ScopeNotApplied, notApplied("the server reached a catalog that the scope left out")
		// SQE refuses a catalog while planning. A NotFound from reading a
		// planned result, such as an evicted ticket, says nothing of the scope.
		case !planned && answered(err, codes.NotFound):
			return ScopeApplied, nil
		}
		return ScopeNotChecked, fmt.Errorf("check the catalog scope: %w", err)
	}
	return ScopeNotChecked, unchecked
}

// probe runs sql for its outcome alone; planned reports that the server
// accepted the statement, whatever reading its result did.
func (e *Engine) probe(ctx context.Context, token, sql string, sign func() (string, error)) (planned bool, err error) {
	cb := queryengine.Callbacks{OnStart: func(queryengine.QueryHandle) { planned = true }}
	err = e.statement(token, sign).Stream(ctx, sql, cb, discard{})
	return planned, err
}

// notApplied says what was seen and what an administrator must fix.
func notApplied(seen string) error {
	return queryengine.NewError(queryengine.CodeUnavailable, Kind, "", seen+
		`; it must enforce the catalog scope (mode = "binding") for the OAuth client that Baleia signs users in with`)
}

// answered reports whether err is the server's answer with one of these codes.
// A failure on this side has no status, so it never matches.
func answered(err error, native ...codes.Code) bool {
	var e *queryengine.Error
	if !errors.As(err, &e) {
		return false
	}
	return slices.ContainsFunc(native, func(c codes.Code) bool { return e.Status == c.String() })
}

type discard struct{}

func (discard) Begin(*arrow.Schema) error         { return nil }
func (discard) Write(rec arrow.RecordBatch) error { rec.Release(); return nil }
func (discard) End(queryengine.Stats) error       { return nil }
