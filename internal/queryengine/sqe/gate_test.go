package sqe_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/sqe"
)

// with is a session spec of token on the catalog "lake".
func with(token string) queryengine.SessionSpec {
	return queryengine.SessionSpec{CatalogToken: token, AllowedCatalogs: []string{"lake"}}
}

// checks counts the checks the server saw: each starts with one unscoped call.
func checks(server *stub) int { return len(server.seen("SELECT 1")) }

func refused(t *testing.T, err error) {
	t.Helper()
	if queryengine.CodeOf(err) != queryengine.CodeUnavailable || !strings.Contains(err.Error(), `mode = "binding"`) {
		t.Errorf("err = %v, want engine_unavailable saying what to fix", err)
	}
}

func TestNoSessionOnAServerThatDoesNotApplyTheScope(t *testing.T) {
	t.Parallel()
	sc := &scopeServer{mode: "union"}
	e, _ := checked(t, sc)
	for range 2 {
		_, err := e.OpenSession(context.Background(), with(userToken("alice")))
		refused(t, err)
	}
	if want := []string{"SELECT 1", "lake map[lake:read_only]", "lake map[]"}; !slices.Equal(sc.log, want) {
		t.Errorf("sent %q, want only one check %q", sc.log, want)
	}
}

func TestResultsExpire(t *testing.T) {
	t.Parallel()
	sc := &scopeServer{mode: "binding"}
	e, server := checked(t, sc)
	s := open(t, e, with(userToken("alice")))

	sc.turn("union")
	sqe.AgeScopeResults(e, 50*time.Second)
	if err := run(s, "fresh", sink{}); err != nil || checks(server) != 1 {
		t.Fatalf("Execute within a minute = %v after %d checks, want no new check", err, checks(server))
	}
	sqe.AgeScopeResults(e, 11*time.Second)
	refused(t, run(s, "stale", sink{}))

	sc.turn("binding")
	sqe.AgeScopeResults(e, 8*time.Second)
	refused(t, run(s, "failed", sink{}))
	if checks(server) != 2 {
		t.Errorf("%d checks, want a failure not asked again within 10 seconds", checks(server))
	}
	sqe.AgeScopeResults(e, 3*time.Second)
	if err := run(s, "fixed", sink{}); err != nil || checks(server) != 3 {
		t.Errorf("Execute after the fix = %v after %d checks, want a third check that passes", err, checks(server))
	}
	if len(server.seen("stale"))+len(server.seen("failed")) != 0 {
		t.Error("a refused statement reached the server")
	}
}

func TestACheckThatCannotRunRefusesItsUserOnly(t *testing.T) {
	t.Parallel()
	e, server := checked(t, &scopeServer{mode: "binding"})
	_, err := e.OpenSession(context.Background(), with(userToken("expired")))
	if queryengine.CodeOf(err) != queryengine.CodePermission {
		t.Errorf("OpenSession with an expired token = %v, want permission_denied", err)
	}
	if err := run(open(t, e, with(userToken("bob"))), "bob", sink{}); err != nil {
		t.Error(err)
	}
	if checks(server) != 2 {
		t.Errorf("%d checks, want bob's own", checks(server))
	}
}

func TestEachOAuthClientIsChecked(t *testing.T) {
	t.Parallel()
	scoped, other := with(userToken("alice")), with(clientToken("another", "bob"))
	for name, first := range map[string]queryengine.SessionSpec{"scoped first": scoped, "other first": other} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, server := checked(t, &scopeServer{mode: "binding"})
			_, _ = e.OpenSession(context.Background(), first)
			s := open(t, e, scoped)
			_, err := e.OpenSession(context.Background(), other)
			refused(t, err)
			before := checks(server)
			if err := run(s, "scoped", sink{}); err != nil {
				t.Fatal(err)
			}
			// A failure of the other client after the pass drops the pass.
			want := before
			if name == "scoped first" {
				want++
			}
			if checks(server) != want {
				t.Errorf("%d checks, want %d", checks(server), want)
			}
			_, err = e.OpenSession(context.Background(), other)
			refused(t, err)
		})
	}

	// The same client id at another provider is another client.
	e, server := checked(t, &scopeServer{mode: "binding"})
	open(t, e, scoped)
	open(t, e, with(jwtOf(`{"iss":"https://other.example.test","azp":"baleia","jti":"eve","sub":"eve"}`)))
	if checks(server) != 2 {
		t.Errorf("%d checks, want one for each issuer", checks(server))
	}
	for _, claims := range []string{`{"azp":"baleia"}`, `{"iss":"https://idp.example.test"}`} {
		if _, err := e.OpenSession(context.Background(), with(jwtOf(claims))); queryengine.CodeOf(err) != queryengine.CodeUserTokenUnsupported {
			t.Errorf("%s: OpenSession = %v, want user_token_unsupported", claims, err)
		}
	}
}

func TestOneCheckAtATime(t *testing.T) {
	t.Parallel()
	sc := &scopeServer{mode: "binding"}
	e, server := checked(t, sc)
	var once sync.Once
	entered, release := make(chan struct{}), make(chan struct{})
	server.answer = func(query, authorization, scope string) error {
		once.Do(func() {
			close(entered)
			<-release
		})
		return sc.answer(query, authorization, scope)
	}

	var wg sync.WaitGroup
	openOne := func() {
		if _, err := e.OpenSession(context.Background(), with(userToken("alice"))); err != nil {
			t.Error(err)
		}
	}
	wg.Go(openOne)
	<-entered
	for range 8 {
		wg.Go(openOne)
	}
	// The check is still held, so only the context can let this one go.
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.OpenSession(gone, with(userToken("bob"))); queryengine.CodeOf(err) != queryengine.CodeCancelled {
		t.Errorf("OpenSession of a cancelled waiter = %v, want cancelled while the check still runs", err)
	}
	close(release)
	wg.Wait()
	if checks(server) != 1 {
		t.Errorf("%d checks, want one", checks(server))
	}
}
