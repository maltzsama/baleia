package flightsql

import (
	"context"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/maltzsama/baleia/internal/queryengine"
	"google.golang.org/grpc"
)

// Statement is how one statement talks to a Flight SQL server.
type Statement struct {
	Client   *flightsql.Client
	EngineID string
	// Outgoing attaches the statement's credentials to each of its calls; a
	// call whose credentials cannot be made is not sent.
	Outgoing func(context.Context) (context.Context, error)
	// MapError types what a call returned.
	MapError func(error) error
	// CallOptions, when set, gives the options of each call, asked for before
	// it is made: a server may say more about an error in its metadata.
	CallOptions func() []grpc.CallOption
	// Abandon, when set, hears of a result that will not be read to its end:
	// a stream that failed or, with refused, a sink that took no more of it.
	// The context is the one Stream was called with.
	Abandon func(ctx context.Context, info *flight.FlightInfo, refused bool)
}

func (st Statement) callOptions() []grpc.CallOption {
	if st.CallOptions == nil {
		return nil
	}
	return st.CallOptions()
}

// Stream sends sql to the server and streams its Arrow result into sink.
func (st Statement) Stream(ctx context.Context, sql string, cb queryengine.Callbacks, sink queryengine.RecordSink) error {
	start := time.Now()
	out, err := st.Outgoing(ctx)
	if err != nil {
		return err
	}
	info, err := st.Client.Execute(out, sql, st.callOptions()...)
	if err != nil {
		return st.MapError(err)
	}
	if cb.OnStart != nil {
		cb.OnStart(queryengine.QueryHandle{EngineID: st.EngineID})
	}
	if len(info.Endpoint) == 0 {
		if err := sink.Begin(arrow.NewSchema(nil, nil)); err != nil {
			return err
		}
		return sink.End(queryengine.Stats{ElapsedMs: time.Since(start).Milliseconds()})
	}
	abandon := func(refused bool) {
		if st.Abandon != nil {
			st.Abandon(ctx, info, refused)
		}
	}
	failed := func(err error) error {
		abandon(false)
		return st.MapError(err)
	}
	// A reader's Release leaves its gRPC stream open, so the streams get a
	// context that ends with this call, however it returns.
	streams, closeStreams := context.WithCancel(ctx)
	defer closeStreams()
	begun := false
	var total int64
	for _, ep := range info.Endpoint {
		out, err := st.Outgoing(streams)
		if err != nil {
			// The server runs the statement, but this is not its answer.
			abandon(false)
			return err
		}
		rdr, err := st.Client.DoGet(out, ep.Ticket, st.callOptions()...)
		if err != nil {
			return failed(err)
		}
		if !begun {
			if err := sink.Begin(rdr.Schema()); err != nil {
				abandon(true)
				rdr.Release()
				return err
			}
			begun = true
		}
		for rdr.Next() {
			rec := rdr.RecordBatch()
			// The sink owns the batch and releases it; retain so it survives
			// the reader's release on the next Next().
			rec.Retain()
			if err := sink.Write(rec); err != nil {
				rec.Release()
				abandon(true)
				rdr.Release()
				return err
			}
			total += rec.NumRows()
		}
		err = rdr.Err()
		rdr.Release()
		if err != nil {
			return failed(err)
		}
	}
	return sink.End(queryengine.Stats{RowCount: total, ElapsedMs: time.Since(start).Milliseconds()})
}
