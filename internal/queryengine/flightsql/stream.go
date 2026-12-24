package flightsql

import (
	"context"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/maltzsama/baleia/internal/queryengine"
)

// Statement is how one statement talks to a Flight SQL server.
type Statement struct {
	Client   *flightsql.Client
	EngineID string
	// Outgoing attaches the statement's credentials to each of its calls.
	Outgoing func(context.Context) context.Context
	// MapError types what a call returned.
	MapError func(error) error
	// Abandon, when set, hears of a result stream that failed.
	Abandon func(context.Context, *flight.FlightInfo)
}

// Stream sends sql to the server and streams its Arrow result into sink.
func (st Statement) Stream(ctx context.Context, sql string, cb queryengine.Callbacks, sink queryengine.RecordSink) error {
	start := time.Now()
	info, err := st.Client.Execute(st.Outgoing(ctx), sql)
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
	failed := func(err error) error {
		if st.Abandon != nil {
			st.Abandon(ctx, info)
		}
		return st.MapError(err)
	}
	begun := false
	var total int64
	for _, ep := range info.Endpoint {
		rdr, err := st.Client.DoGet(st.Outgoing(ctx), ep.Ticket)
		if err != nil {
			return failed(err)
		}
		if !begun {
			if err := sink.Begin(rdr.Schema()); err != nil {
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
