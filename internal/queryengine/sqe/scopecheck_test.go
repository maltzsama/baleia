package sqe_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/sqe"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// scopeServer answers as SQE 0.59.1 was measured to.
type scopeServer struct {
	mode            string // binding, union or off
	expired, broken bool   // broken: a call with an empty scope fails
	// evicted: the result of a call with an empty scope is gone when read.
	evicted bool

	mu sync.Mutex // guards mode and log
	// log has each statement and the catalogs of its scope, in order.
	log []string
}

func claimsOf(jws string) (claims struct {
	Azp      string            `json:"azp"`
	Jti      string            `json:"jti"`
	Catalogs map[string]string `json:"catalogs"`
}) {
	if parts := strings.Split(jws, "."); len(parts) == 3 {
		payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
		_ = json.Unmarshal(payload, &claims)
	}
	return claims
}

func (sc *scopeServer) answer(query, authorization, scope string) error {
	name, _, listing := strings.Cut(strings.TrimPrefix(query, `SELECT * FROM "`), `".information_schema`)
	entry := query
	if listing {
		entry = name
	}
	if scope != "" {
		entry += fmt.Sprintf(" %v", claimsOf(scope).Catalogs)
	}
	sc.mu.Lock()
	sc.log = append(sc.log, entry)
	mode := sc.mode
	sc.mu.Unlock()

	user := claimsOf(strings.TrimPrefix(authorization, "Bearer "))
	enforced := mode != "off" && user.Azp == "baleia"
	_, listed := claimsOf(scope).Catalogs[name]
	switch {
	case sc.expired || user.Jti == "expired" || enforced && scope == "":
		return status.Error(codes.Unauthenticated, "refused "+authorization+" scope "+scope)
	case !listing || !enforced:
		return nil
	case sc.broken && len(claimsOf(scope).Catalogs) == 0:
		return status.Error(codes.Unavailable, "going away")
	case !listed && mode == "binding":
		return status.Error(codes.NotFound, "Catalog '"+name+"' not found")
	case listed && name != "lake" && name != "sales":
		return status.Error(codes.Internal, "unknown catalog '"+name+"' in 3-part identifier; configured catalogs are [lake, sales]")
	}
	return nil
}

func (sc *scopeServer) read(_, scope string) error {
	if sc.evicted && scope != "" && len(claimsOf(scope).Catalogs) == 0 {
		return status.Error(codes.NotFound, "no such ticket")
	}
	return nil
}

// turn changes the server's mode, as an operator would.
func (sc *scopeServer) turn(mode string) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.mode = mode
}

// checked serves sc and returns an engine of it.
func checked(t *testing.T, sc *scopeServer) (*sqe.Engine, *stub) {
	t.Helper()
	server, cfg := serve(t)
	server.answer, server.read = sc.answer, sc.read
	e, err := spec(t).Factory(context.Background(), queryengine.EngineRow{IdentityMode: queryengine.IdentityPerUser}, cfg, dialer(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e.(*sqe.Engine), server
}

func TestCheckScope(t *testing.T) {
	t.Parallel()
	const (
		unscoped = "SELECT 1"
		listed   = "lake map[lake:read_only]"
		empty    = "lake map[]"
	)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	alice, lake := userToken("alice"), []string{"lake"}
	tests := []struct {
		name     string
		server   *scopeServer
		ctx      context.Context
		token    string
		catalogs []string
		verdict  sqe.ScopeVerdict
		code     queryengine.ErrorCode
		sent     []string
	}{
		{name: "binding checks one catalog", server: &scopeServer{mode: "binding"}, token: alice, catalogs: []string{"lake", "sales"},
			verdict: sqe.ScopeApplied, sent: []string{unscoped, listed, empty}},
		// The stub returns no rows, as SQE does to a user without a grant.
		{name: "user who can read no catalog", server: &scopeServer{mode: "binding"}, token: userToken("nobody"), catalogs: lake,
			verdict: sqe.ScopeApplied, sent: []string{unscoped, listed, empty}},
		{name: "union", server: &scopeServer{mode: "union"}, token: alice, catalogs: lake,
			verdict: sqe.ScopeNotApplied, code: queryengine.CodeUnavailable, sent: []string{unscoped, listed, empty}},
		{name: "off", server: &scopeServer{mode: "off"}, token: alice, catalogs: lake,
			verdict: sqe.ScopeNotApplied, code: queryengine.CodeUnavailable, sent: []string{unscoped}},
		{name: "token of another client", server: &scopeServer{mode: "binding"}, token: clientToken("another", "alice"), catalogs: lake,
			verdict: sqe.ScopeNotApplied, code: queryengine.CodeUnavailable, sent: []string{unscoped}},
		{name: "first catalog unknown", server: &scopeServer{mode: "binding"}, token: alice, catalogs: []string{"ghost", "lake"},
			verdict: sqe.ScopeApplied, sent: []string{unscoped, "ghost map[ghost:read_only]", listed, empty}},
		{name: "no catalog known", server: &scopeServer{mode: "binding"}, token: alice, catalogs: []string{"ghost", "phantom"},
			code: queryengine.CodeNotFound, sent: []string{unscoped, "ghost map[ghost:read_only]", "phantom map[phantom:read_only]"}},
		{name: "no catalog given", server: &scopeServer{mode: "binding"}, token: alice,
			code: queryengine.CodeInternal, sent: []string{unscoped}},
		{name: "expired token", server: &scopeServer{mode: "binding", expired: true}, token: alice, catalogs: []string{"lake", "sales"},
			code: queryengine.CodePermission, sent: []string{unscoped, listed}},
		{name: "empty-scope call breaks", server: &scopeServer{mode: "binding", broken: true}, token: alice, catalogs: []string{"lake", "sales"},
			code: queryengine.CodeUnavailable, sent: []string{unscoped, listed, empty}},
		{name: "union loses the empty-scope result", server: &scopeServer{mode: "union", evicted: true}, token: alice, catalogs: lake,
			code: queryengine.CodeNotFound, sent: []string{unscoped, listed, empty}},
		{name: "token that takes no scope", server: &scopeServer{mode: "binding"}, token: jwtOf(`{"azp":"baleia"}`), catalogs: []string{"lake", "sales"},
			code: queryengine.CodeUserTokenUnsupported, sent: []string{unscoped}},
		{name: "no token", server: &scopeServer{mode: "off"}, catalogs: lake,
			code: queryengine.CodeUserSignInRequired},
		{name: "cancelled", server: &scopeServer{mode: "binding"}, ctx: cancelled, token: alice, catalogs: lake,
			code: queryengine.CodeCancelled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := tt.ctx
			if ctx == nil {
				ctx = context.Background()
			}
			e, server := checked(t, tt.server)
			verdict, err := e.CheckScope(ctx, tt.token, tt.catalogs)
			if verdict != tt.verdict || queryengine.CodeOf(err) != tt.code {
				t.Errorf("CheckScope = %d, %v; want %d, code %q", verdict, err, tt.verdict, tt.code)
			}
			if !slices.Equal(tt.server.log, tt.sent) {
				t.Errorf("sent %q, want %q", tt.server.log, tt.sent)
			}
			// Every call of a statement, not just its first.
			for sql, scopes := range server.scopes {
				for _, scope := range scopes {
					if (scope == "") != (sql == unscoped) {
						t.Errorf("%s sent scope %q", sql, scope)
					}
					if err != nil && scope != "" && strings.Contains(err.Error(), signature(scope)) {
						t.Errorf("err = %v, carries a part of a scope", err)
					}
				}
			}
			if err != nil && tt.token != "" && strings.Contains(err.Error(), signature(tt.token)) {
				t.Errorf("err = %v, carries a part of the token", err)
			}
			if tt.server.expired && (err == nil || !strings.Contains(err.Error(), "[redacted]")) {
				t.Errorf("err = %v, want the echoed scope redacted", err)
			}
		})
	}
}

// TestCheckScopeRecovers: nothing of a verdict stays on the engine.
func TestCheckScopeRecovers(t *testing.T) {
	t.Parallel()
	sc := &scopeServer{mode: "union"}
	e, _ := checked(t, sc)
	for _, want := range []sqe.ScopeVerdict{sqe.ScopeNotApplied, sqe.ScopeApplied} {
		if got, err := e.CheckScope(context.Background(), userToken("alice"), []string{"lake"}); got != want {
			t.Errorf("CheckScope = %d, %v; want %d", got, err, want)
		}
		sc.turn("binding")
	}
	var forgotten sqe.ScopeVerdict
	if forgotten != sqe.ScopeNotChecked {
		t.Errorf("the zero verdict is %d, want not checked", forgotten)
	}
}
