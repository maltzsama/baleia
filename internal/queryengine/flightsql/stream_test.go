package flightsql

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
)

// holdingServer answers every statement with one row and then holds the result
// open. It counts the cancels of both kinds.
type holdingServer struct {
	flightsql.BaseServer
	cancelQuery, cancelFlightInfo atomic.Int32
	// closed hears of a result stream that the client ended.
	closed chan struct{}
}

var holdingSchema = arrow.NewSchema([]arrow.Field{{Name: "n", Type: arrow.PrimitiveTypes.Int64}}, nil)

func (*holdingServer) GetFlightInfoStatement(_ context.Context, q flightsql.StatementQuery, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	ticket, err := flightsql.CreateStatementQueryTicket([]byte(q.GetQuery()))
	return &flight.FlightInfo{FlightDescriptor: desc, Endpoint: []*flight.FlightEndpoint{{Ticket: &flight.Ticket{Ticket: ticket}}}}, err
}

func (s *holdingServer) DoGetStatement(ctx context.Context, _ flightsql.StatementQueryTicket) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	b := array.NewRecordBuilder(memory.DefaultAllocator, holdingSchema)
	defer b.Release()
	b.Field(0).(*array.Int64Builder).Append(1)
	ch := make(chan flight.StreamChunk, 1)
	ch <- flight.StreamChunk{Data: b.NewRecordBatch()}
	go func() {
		<-ctx.Done()
		s.closed <- struct{}{}
		close(ch)
	}()
	return holdingSchema, ch, nil
}

func (s *holdingServer) CancelQuery(context.Context, flightsql.ActionCancelQueryRequest) (flightsql.CancelResult, error) {
	s.cancelQuery.Add(1)
	return flightsql.CancelResultCancelled, nil
}

func (s *holdingServer) CancelFlightInfo(context.Context, *flight.CancelFlightInfoRequest) (flight.CancelFlightInfoResult, error) {
	s.cancelFlightInfo.Add(1)
	return flight.CancelFlightInfoResult{Status: flight.CancelStatusCancelled}, nil
}

func holdingSession(t *testing.T) (queryengine.Session, *holdingServer) {
	t.Helper()
	srv := &holdingServer{closed: make(chan struct{}, 1)}
	server := flight.NewServerWithMiddleware(nil)
	server.RegisterFlightService(flightsql.NewFlightServer(srv))
	if err := server.Init("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve() }()
	t.Cleanup(server.Shutdown)
	host, port, err := net.SplitHostPort(server.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	d, err := connections.NewDialer(connections.DialerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := connections.Config{Values: map[string]string{"host": host, "port": port, "tls": "false", "auth": "none"}}
	e, err := newEngine(dialect.NewRegistry().MustGet(dialect.FlightSQL))(context.Background(), queryengine.EngineRow{}, cfg, d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	s, err := e.OpenSession(context.Background(), queryengine.SessionSpec{})
	if err != nil {
		t.Fatal(err)
	}
	return s, srv
}

var errRefused = errors.New("the sink takes no more")

// refusing runs before on the first batch, then returns err.
type refusing struct {
	discard
	before func()
	err    error
}

func (r *refusing) Write(rec arrow.RecordBatch) error {
	r.before()
	if r.err == nil {
		rec.Release()
	}
	return r.err
}

// TestAbandonedResult: what a generic server is sent, and that the result
// stream ends with the call although the caller's context lives on.
func TestAbandonedResult(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name            string
		cancel          bool
		err             error
		wantFlightInfos int32
	}{
		{name: "sink refuses", err: errRefused},
		// A refusing sink sends nothing, whatever became of the context.
		{name: "sink refuses, context ended", cancel: true, err: errRefused},
		{name: "context ended", cancel: true, wantFlightInfos: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, server := holdingSession(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := &refusing{err: tt.err, before: func() {
				if tt.cancel {
					cancel()
				}
			}}
			err := s.Execute(ctx, "SELECT 1", queryengine.Callbacks{}, out)
			if tt.err != nil && !errors.Is(err, tt.err) || tt.err == nil && queryengine.CodeOf(err) != queryengine.CodeCancelled {
				t.Errorf("Execute = %v", err)
			}
			select {
			case <-server.closed:
			case <-time.After(10 * time.Second):
				t.Fatal("the result stream stayed open")
			}
			if got := server.cancelFlightInfo.Load(); got != tt.wantFlightInfos {
				t.Errorf("%d CancelFlightInfo calls, want %d", got, tt.wantFlightInfos)
			}
			if got := server.cancelQuery.Load(); got != 0 {
				t.Errorf("%d CancelQuery calls, want none", got)
			}
		})
	}
}
