package sqe

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/queryengine"
)

// How long a result of CheckScope stands. A pass ends so that a server that
// stops applying the scope is noticed; a failure ends sooner so that a fixed
// server is, without asking a broken one at every statement.
const (
	passLifetime    = time.Minute
	failureLifetime = 10 * time.Second
)

// oauthClient is whom a result speaks for: SQE applies the scope to one client
// and silently ignores it for the others.
type oauthClient struct{ issuer, azp string }

// scopeResult is a verdict of CheckScope; its zero value is not a pass.
type scopeResult struct {
	at      time.Time
	applied bool
	refusal queryengine.Error
}

// scopeGate holds the results of one engine instance, in this process only.
type scopeGate struct {
	// checking has one slot, so one check runs at a time and whoever waits for
	// it can still give up with its context.
	checking chan struct{}

	mu      sync.Mutex
	results map[oauthClient]scopeResult
}

func newScopeGate() *scopeGate {
	return &scopeGate{checking: make(chan struct{}, 1), results: map[oauthClient]scopeResult{}}
}

// CheckReadiness asks the gate that every session passes, cache included.
func (e *Engine) CheckReadiness(ctx context.Context, token string, catalogs []string) (bool, error) {
	verdict, err := e.scopeVerdict(ctx, token, catalogs)
	return verdict == ScopeNotApplied, err
}

// requireScope lets a statement go on only if the server applies the scope to
// the OAuth client of token.
func (e *Engine) requireScope(ctx context.Context, token string, catalogs []string) error {
	_, err := e.scopeVerdict(ctx, token, catalogs)
	return err
}

// scopeVerdict is CheckScope through the cache; the error is nil only for
// ScopeApplied.
func (e *Engine) scopeVerdict(ctx context.Context, token string, catalogs []string) (ScopeVerdict, error) {
	azp, _, _ := auth.AccessTokenClaims(token)
	client := oauthClient{issuer: auth.TokenIssuer(token), azp: azp}
	if client.issuer == "" || client.azp == "" {
		return ScopeNotChecked, queryengine.NewUserTokenError(queryengine.CodeUserTokenUnsupported, Kind)
	}
	if known, err := e.gate.result(client); known {
		return cached(err)
	}
	select {
	case e.gate.checking <- struct{}{}:
	case <-ctx.Done():
		return ScopeNotChecked, fmt.Errorf("wait for the catalog scope check: %w", ctx.Err())
	}
	defer func() { <-e.gate.checking }()
	// The check that was waited for may have answered for this client.
	if known, err := e.gate.result(client); known {
		return cached(err)
	}
	verdict, err := e.CheckScope(ctx, token, catalogs)
	e.gate.record(client, verdict, err)
	return verdict, err
}

// cached is the verdict behind a kept result: only passes and refusals are kept.
func cached(refusal error) (ScopeVerdict, error) {
	if refusal != nil {
		return ScopeNotApplied, refusal
	}
	return ScopeApplied, nil
}

// result is what still stands for client; known is false when it must be checked.
func (g *scopeGate) result(client oauthClient) (known bool, refusal error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r, ok := g.results[client]
	lifetime := failureLifetime
	if r.applied {
		lifetime = passLifetime
	}
	switch {
	case !ok || time.Since(r.at) > lifetime:
		return false, nil
	case r.applied:
		return true, nil
	}
	return true, &r.refusal
}

// record keeps a verdict. ScopeNotChecked says nothing about the server, so it
// is not kept: it refuses its own user only.
func (g *scopeGate) record(client oauthClient, verdict ScopeVerdict, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch verdict {
	case ScopeApplied:
		g.results[client] = scopeResult{at: time.Now(), applied: true}
	case ScopeNotApplied:
		// The server may have changed for every client.
		maps.DeleteFunc(g.results, func(_ oauthClient, r scopeResult) bool { return r.applied })
		r := scopeResult{at: time.Now()}
		var refusal *queryengine.Error
		if errors.As(err, &refusal) {
			r.refusal = *refusal
		}
		g.results[client] = r
	}
}
