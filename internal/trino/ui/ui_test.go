package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/trino"
)

// coordinator is a fake Trino 484 coordinator: a form login that sets the
// Trino-UI-Token cookie, and the three UI endpoints behind it.
type coordinator struct {
	authType      string
	user, pass    string
	insecure      bool // form login without a password (no authentication configured)
	authenticated bool // the coordinator needs no login
	logins        atomic.Int32
	authInfoCalls atomic.Int32
	token         atomic.Value // the cookie value a request must carry
	failStatusFor string       // a node whose status answers 500
	goneNode      string       // a node whose status answers 404
}

func (c *coordinator) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ui/auth/info", func(w http.ResponseWriter, r *http.Request) {
		c.authInfoCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"authType": c.authType, "passwordAllowed": c.authType == "form" && !c.insecure, "authenticated": c.authenticated})
	})
	mux.HandleFunc("POST /ui/auth/login", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Username, Password string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Username != c.user || (!c.insecure && body.Password != c.pass) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		n := c.logins.Add(1)
		token := "session-" + string(rune('0'+n))
		c.token.Store(token)
		http.SetCookie(w, &http.Cookie{Name: "Trino-UI-Token", Value: token, Path: "/ui"})
		w.WriteHeader(http.StatusNoContent)
	})
	authed := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			ck, err := r.Cookie("Trino-UI-Token")
			if !c.authenticated && (err != nil || ck.Value != c.token.Load()) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("GET /ui/api/stats", authed(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"runningQueries":2,"blockedQueries":1,"queuedQueries":3,"activeCoordinators":1,"activeWorkers":2,"runningDrivers":7,"totalAvailableProcessors":32,"reservedMemory":1048576.0,"totalInputRows":1000,"totalInputBytes":5000,"totalCpuTimeSecs":12.5}`))
	}))
	mux.HandleFunc("GET /ui/api/worker", authed(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"nodeId":"coord","nodeIp":"10.0.0.1","nodeVersion":"484","coordinator":true,"state":"active"},{"nodeId":"w1","nodeIp":"10.0.0.2","nodeVersion":"484","coordinator":false,"state":"active"},{"nodeId":"w2","nodeIp":"10.0.0.3","nodeVersion":"484","coordinator":false,"state":"active"}]`))
	}))
	mux.HandleFunc("GET /ui/api/worker/{id}/status", authed(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		switch id {
		case c.failStatusFor:
			w.WriteHeader(http.StatusInternalServerError)
			return
		case c.goneNode:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"nodeId":"` + id + `","uptime":"1.50h","processors":16,"processCpuLoad":0.25,"systemCpuLoad":0.5,"heapUsed":1000,"heapAvailable":4000,"nonHeapUsed":300,"memoryInfo":{"pool":{"maxBytes":3000,"reservedBytes":200,"freeBytes":2800}}}`))
	}))
	return mux
}

func newClient(t *testing.T, c *coordinator, password string) *Client {
	t.Helper()
	srv := httptest.NewServer(c.handler())
	t.Cleanup(srv.Close)
	return New(srv.URL, "svc", password, srv.Client())
}

func fake() *coordinator { return &coordinator{authType: "form", user: "svc", pass: "pw"} }

func TestClient_Stats(t *testing.T) {
	t.Parallel()
	c := fake()
	cl := newClient(t, c, "pw")
	got, err := cl.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := Stats{
		RunningQueries: 2, BlockedQueries: 1, QueuedQueries: 3, ActiveCoordinators: 1, ActiveWorkers: 2,
		RunningDrivers: 7, TotalAvailableProcessors: 32, ReservedMemory: 1048576,
		TotalInputRows: 1000, TotalInputBytes: 5000, TotalCPUTimeSecs: 12.5,
	}
	if *got != want {
		t.Fatalf("stats = %+v, want %+v", *got, want)
	}
	// The session is kept: a second read does not log in again.
	if _, err := cl.Stats(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := c.logins.Load(); n != 1 {
		t.Fatalf("logins = %d, want 1", n)
	}
}

func TestClient_Workers(t *testing.T) {
	t.Parallel()
	cl := newClient(t, fake(), "pw")
	nodes, err := cl.Workers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 3 || !nodes[0].Coordinator || nodes[1].NodeID != "w1" {
		t.Fatalf("nodes = %+v", nodes)
	}
	st := nodes[1].Status
	if st == nil {
		t.Fatal("no status")
	}
	if st.Uptime != 90*time.Minute || st.Processors != 16 || st.ProcessCPULoad != 0.25 || st.SystemCPULoad != 0.5 {
		t.Fatalf("status = %+v", *st)
	}
	if st.HeapUsed != 1000 || st.HeapAvailable != 4000 || st.NonHeapUsed != 300 {
		t.Fatalf("heap = %+v", *st)
	}
	if st.Pool != (Pool{MaxBytes: 3000, ReservedBytes: 200, FreeBytes: 2800}) {
		t.Fatalf("pool = %+v", st.Pool)
	}
}

// A node whose status cannot be read stays listed without one, and a node that
// left (404) does not turn the whole UI into "unavailable".
func TestClient_Workers_PartialFailure(t *testing.T) {
	t.Parallel()
	c := fake()
	c.failStatusFor, c.goneNode = "w1", "w2"
	cl := newClient(t, c, "pw")
	nodes, err := cl.Workers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if nodes[0].Status == nil || nodes[1].Status != nil || nodes[2].Status != nil {
		t.Fatalf("statuses = %v %v %v", nodes[0].Status, nodes[1].Status, nodes[2].Status)
	}
	if _, err := cl.Stats(context.Background()); err != nil {
		t.Fatalf("stats after a departed node: %v", err)
	}
}

func TestClient_RenewsAnExpiredSession(t *testing.T) {
	t.Parallel()
	c := fake()
	cl := newClient(t, c, "pw")
	if _, err := cl.Stats(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.token.Store("rotated") // the coordinator restarted: the old cookie is refused
	if _, err := cl.Stats(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := c.logins.Load(); n != 2 {
		t.Fatalf("logins = %d, want 2", n)
	}
}

func TestClient_Unavailable(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		authType string
		password string
	}{
		"another authentication type": {"oauth2", "pw"},
		"no password":                 {"form", ""},
		"jwt":                         {"jwt", "pw"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := fake()
			c.authType = tc.authType
			cl := newClient(t, c, tc.password)
			if _, err := cl.Stats(context.Background()); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("Stats error = %v, want ErrUnavailable", err)
			}
			if _, err := cl.Workers(context.Background()); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("Workers error = %v, want ErrUnavailable", err)
			}
		})
	}
}

// A coordinator without authentication takes a user name only, or no login.
func TestClient_NoAuthentication(t *testing.T) {
	t.Parallel()
	t.Run("a form login without a password", func(t *testing.T) {
		t.Parallel()
		c := fake()
		c.insecure = true
		cl := newClient(t, c, "")
		if _, err := cl.Stats(context.Background()); err != nil {
			t.Fatal(err)
		}
		if c.logins.Load() != 1 {
			t.Fatalf("logins = %d, want 1", c.logins.Load())
		}
	})
	t.Run("no login at all", func(t *testing.T) {
		t.Parallel()
		c := fake()
		c.authenticated = true
		cl := newClient(t, c, "")
		if _, err := cl.Stats(context.Background()); err != nil {
			t.Fatal(err)
		}
		if c.logins.Load() != 0 {
			t.Fatalf("logins = %d, want 0", c.logins.Load())
		}
	})
}

func TestClient_WrongPasswordIsUnavailable(t *testing.T) {
	t.Parallel()
	cl := newClient(t, fake(), "nope")
	if _, err := cl.Stats(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable", err)
	}
}

// With the UI disabled the coordinator has no /ui at all.
func TestClient_UIDisabled(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	cl := New(srv.URL, "svc", "pw", srv.Client())
	if _, err := cl.Stats(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable", err)
	}
}

// An "unavailable" answer is trusted for a while, so a poller that runs every
// few seconds does not probe a coordinator without a UI on each pass.
func TestClient_UnavailableIsRememberedThenReprobed(t *testing.T) {
	t.Parallel()
	c := fake()
	c.authType = "oauth2"
	cl := newClient(t, c, "pw")
	now := time.Now()
	cl.now = func() time.Time { return now }
	for range 3 {
		if _, err := cl.Stats(context.Background()); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("error = %v", err)
		}
	}
	if n := c.authInfoCalls.Load(); n != 1 {
		t.Fatalf("probes = %d, want 1", n)
	}
	now = now.Add(retryAfterUnavailable + time.Second)
	c.authType = "form" // the operator enabled form login
	if _, err := cl.Stats(context.Background()); err != nil {
		t.Fatalf("after the re-probe: %v", err)
	}
}

// An unreachable coordinator is a transport failure, not "no UI": the caller's
// fallback would fail too.
func TestClient_Unreachable(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	cl := New(url, "svc", "pw", http.DefaultClient)
	_, err := cl.Stats(context.Background())
	var te *trino.TransportError
	if !errors.As(err, &te) || errors.Is(err, ErrUnavailable) {
		t.Fatalf("error = %v, want a TransportError", err)
	}
}

func TestPathEscape(t *testing.T) {
	t.Parallel()
	if got := pathEscape("node-1.a_b"); got != "node-1.a_b" {
		t.Fatalf("plain id changed: %q", got)
	}
	if got := pathEscape("a/../b c"); got != "a%2F..%2Fb%20c" {
		t.Fatalf("escaped = %q", got)
	}
}
