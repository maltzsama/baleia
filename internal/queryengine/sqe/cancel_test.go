package sqe_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/sqe"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *stub) CancelQuery(ctx context.Context, req flightsql.ActionCancelQueryRequest) (flightsql.CancelResult, error) {
	s.record(ctx, "cancel")
	ticket, err := flightsql.GetStatementQueryTicket(req.GetInfo().GetEndpoint()[0].GetTicket())
	if err != nil {
		return flightsql.CancelResultUnspecified, err
	}
	s.mu.Lock()
	s.cancelled = append(s.cancelled, word(string(ticket.GetStatementHandle())))
	s.mu.Unlock()
	if s.cancel != nil {
		if err := s.cancel(ctx); err != nil {
			return flightsql.CancelResultUnspecified, err
		}
	}
	return flightsql.CancelResultCancelled, nil
}

// CancelFlightInfo is what SQE does not know.
func (s *stub) CancelFlightInfo(ctx context.Context, _ *flight.CancelFlightInfoRequest) (flight.CancelFlightInfoResult, error) {
	s.record(ctx, "cancel-flight-info")
	return flight.CancelFlightInfoResult{Status: flight.CancelStatusCancelled}, nil
}

func (s *stub) named() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.cancelled)
}

// hooks is a sink that may refuse a result; a refused batch stays the caller's.
type hooks struct {
	begin, end func() error
	write      func() error
}

func call(f func() error) error {
	if f == nil {
		return nil
	}
	return f()
}

func (h hooks) Begin(*arrow.Schema) error   { return call(h.begin) }
func (h hooks) End(queryengine.Stats) error { return call(h.end) }
func (h hooks) Write(r arrow.RecordBatch) error {
	if err := call(h.write); err != nil {
		return err
	}
	r.Release()
	return nil
}

var errRefused = errors.New("the sink takes no more")

func refuse() error { return errRefused }

func cancelEngine(t *testing.T, logger *slog.Logger) (*sqe.Engine, *stub) {
	t.Helper()
	server, cfg := serve(t)
	return engineAt(t, cfg, logger), server
}

func engineAt(t *testing.T, cfg connections.Config, logger *slog.Logger) *sqe.Engine {
	t.Helper()
	factory := sqe.Spec(dialect.NewRegistry().MustGet(dialect.SQE), signer(t), logger).Factory
	e, err := factory(context.Background(), queryengine.EngineRow{ID: "engine-1", IdentityMode: queryengine.IdentityPerUser}, cfg, dialer(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e.(*sqe.Engine)
}

func TestAbandonedStatementIsCancelled(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, sql string
		timeout   time.Duration
		// sink gets what cancels the statement's context.
		sink func(cancel context.CancelFunc) hooks
		want func(error) bool
	}{
		{
			name: "cancelled context", sql: "HOLD",
			sink: func(cancel context.CancelFunc) hooks {
				return hooks{begin: func() error { cancel(); return nil }}
			},
			want: func(err error) bool { return queryengine.CodeOf(err) == queryengine.CodeCancelled },
		},
		{
			name: "deadline", sql: "HOLD", timeout: time.Second,
			sink: func(context.CancelFunc) hooks { return hooks{} },
			want: func(err error) bool { return queryengine.CodeOf(err) == queryengine.CodeTimeout },
		},
		{
			name: "sink refuses the schema", sql: "HOLD",
			sink: func(context.CancelFunc) hooks { return hooks{begin: refuse} },
			want: func(err error) bool { return errors.Is(err, errRefused) },
		},
		{
			name: "sink refuses a batch", sql: "HOLD",
			sink: func(context.CancelFunc) hooks { return hooks{write: refuse} },
			want: func(err error) bool { return errors.Is(err, errRefused) },
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e, server := cancelEngine(t, nil)
			// What the session would take for a next statement changes while
			// this one runs.
			var later atomic.Bool
			s := open(t, e, queryengine.SessionSpec{
				CatalogToken: userToken("mine"), ReadOnly: true, Timeout: tt.timeout,
				CatalogTokenSource: func(context.Context) (string, error) {
					if later.Load() {
						return userToken("other"), nil
					}
					return userToken("mine"), nil
				},
				AllowedCatalogsSource: func(context.Context) ([]string, error) {
					if later.Load() {
						return []string{"other"}, nil
					}
					return []string{"lake", "sales"}, nil
				},
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := tt.sink(cancel)
			begin := out.begin
			out.begin = func() error {
				later.Store(true)
				return call(begin)
			}
			if err := runWith(ctx, s, tt.sql, out); !tt.want(err) {
				t.Errorf("Execute = %v", err)
			}
			if got := server.named(); !slices.Equal(got, []string{tt.sql}) {
				t.Fatalf("CancelQuery named %q, want %s once", got, tt.sql)
			}
			if got := server.seen("cancel"); !slices.Equal(got, []string{"Bearer " + userToken("mine")}) {
				t.Errorf("cancel sent %q, want the statement's token", got)
			}
			scope := server.sent("cancel")[0]
			wantScope(t, scope, "mine", map[string]any{"lake": "read_only", "sales": "read_only"})
			if slices.Contains(server.sent(tt.sql), scope) {
				t.Error("the cancel reused a scope of the statement")
			}
			if n := len(server.seen("cancel-flight-info")); n != 0 {
				t.Errorf("%d CancelFlightInfo calls, want none", n)
			}
		})
	}
}

func TestStatementThatEndedIsNotCancelled(t *testing.T) {
	t.Parallel()
	e, server := cancelEngine(t, nil)
	s := open(t, e, queryengine.SessionSpec{CatalogToken: userToken("ended"), AllowedCatalogs: []string{"lake"}})
	server.read = func(query, _ string) error {
		if word(query) == "GONE" {
			return status.Error(codes.NotFound, "no such ticket")
		}
		return nil
	}
	for sql, tt := range map[string]struct {
		out  hooks
		want queryengine.ErrorCode
	}{
		"ROWS":   {},
		"BREAK":  {want: queryengine.CodePermission},
		"GONE":   {want: queryengine.CodeNotFound},
		"REFUSE": {want: queryengine.CodePermission},
		// Every row was read: there is nothing left to stop.
		"SELECT 2": {out: hooks{end: refuse}},
	} {
		err := runWith(t.Context(), s, sql, tt.out)
		switch {
		case tt.out.end != nil:
			if !errors.Is(err, errRefused) {
				t.Errorf("%s: err = %v", sql, err)
			}
		case tt.want == "" && err != nil, tt.want != "" && queryengine.CodeOf(err) != tt.want:
			t.Errorf("%s: err = %v, want %q", sql, err, tt.want)
		}
	}
	if got := server.named(); len(got) != 0 {
		t.Errorf("CancelQuery named %q, want none", got)
	}
}

func TestScopeCheckIsNotCancelled(t *testing.T) {
	t.Parallel()
	e, server := cancelEngine(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// The check ends with its context while it reads a result.
	server.read = func(string, string) error {
		cancel()
		return status.Error(codes.Canceled, "gone")
	}
	verdict, err := e.CheckScope(ctx, userToken("check"), []string{"lake"})
	if verdict != sqe.ScopeNotChecked || err == nil {
		t.Errorf("CheckScope = %v, %v, want not checked", verdict, err)
	}
	if got := server.named(); len(got) != 0 {
		t.Errorf("CancelQuery named %q, want none", got)
	}
}

// overdue has passed its deadline and does not say so yet.
type overdue struct{ context.Context }

func (overdue) Deadline() (time.Time, bool) { return time.Now().Add(-time.Second), true }

func TestDeadlinePassedBeforeTheContextSaysSo(t *testing.T) {
	t.Parallel()
	if !sqe.Ended(overdue{context.Background()}) {
		t.Error("a passed deadline is not an end")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
	defer cancel()
	if sqe.Ended(ctx) || sqe.Ended(context.Background()) {
		t.Error("a live context is an end")
	}
}

func TestCancelIsBestEffort(t *testing.T) {
	t.Parallel()
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		var log bytes.Buffer
		e, server := cancelEngine(t, slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
		var left time.Duration
		server.cancel = func(ctx context.Context) error {
			if deadline, ok := ctx.Deadline(); ok {
				left = time.Until(deadline)
			}
			return status.Error(codes.PermissionDenied, "refused "+server.seen("cancel")[0]+" "+server.sent("cancel")[0])
		}
		s := open(t, e, queryengine.SessionSpec{CatalogToken: userToken("refused"), AllowedCatalogs: []string{"lake"}})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		err := runWith(ctx, s, "HOLD", hooks{begin: func() error { cancel(); return nil }})
		if queryengine.CodeOf(err) != queryengine.CodeCancelled || strings.Contains(err.Error(), "refused") {
			t.Errorf("Execute = %v, want the statement's own cancellation", err)
		}
		if left <= 0 || left > 5*time.Second {
			t.Errorf("the cancel had %v to run, want at most 5s", left)
		}
		if n := len(server.named()); n != 1 {
			t.Fatalf("%d CancelQuery calls, want one", n)
		}
		got := log.String()
		if !strings.Contains(got, "level=DEBUG") || !strings.Contains(got, "code=PermissionDenied") {
			t.Errorf("log = %q, want the refusal at debug", got)
		}
		for _, secret := range []string{signature(userToken("refused")), signature(server.sent("cancel")[0]), "HOLD"} {
			if strings.Contains(got, secret) {
				t.Errorf("log = %q, carries the token, the scope or the SQL", got)
			}
		}
	})
	t.Run("hangs", func(t *testing.T) {
		t.Parallel()
		e, server := cancelEngine(t, nil)
		sqe.SetCancelTimeout(e, time.Second)
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		server.cancel = func(context.Context) error {
			<-release
			return nil
		}
		s := open(t, e, queryengine.SessionSpec{CatalogToken: userToken("hangs"), AllowedCatalogs: []string{"lake"}})
		done := make(chan error, 1)
		go func() {
			done <- runWith(t.Context(), s, "ROWS", hooks{write: refuse})
		}()
		select {
		case err := <-done:
			if !errors.Is(err, errRefused) || err.Error() != errRefused.Error() {
				t.Errorf("Execute = %v, want the sink's error", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("Execute waits for a cancel that hangs")
		}
		if got := server.named(); !slices.Equal(got, []string{"ROWS"}) {
			t.Errorf("CancelQuery named %q, want ROWS once", got)
		}
	})
}
