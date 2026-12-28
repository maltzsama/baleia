package trino

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/maltzsama/baleia/internal/arrowipc"
	"github.com/maltzsama/baleia/internal/queryengine"
	trinoclient "github.com/maltzsama/baleia/internal/trino"
)

// session is client-side state: what the next request must send.
type session struct {
	engine *Engine
	spec   queryengine.SessionSpec
	mu     sync.Mutex
	// execMu serializes the credential/scope refresh with the request build.
	// The Session contract runs statements one at a time; this is defense in
	// depth so a concurrent Execute during a revocation cannot build a request
	// from a stale scope.
	execMu     sync.Mutex
	catalog    string
	schema     string
	properties map[string]string
	prepared   map[string]string
}

func newSession(e *Engine, spec queryengine.SessionSpec) *session {
	s := &session{
		engine:     e,
		spec:       spec,
		catalog:    spec.Catalog,
		schema:     strings.Join(spec.Schema, "."),
		properties: map[string]string{},
		prepared:   map[string]string{},
	}
	if spec.Timeout > 0 {
		// Trino enforces it too (#84). Whole seconds, rounded up so a
		// sub-second timeout never becomes 0s.
		secs := int64((spec.Timeout + time.Second - 1) / time.Second)
		s.properties["query_max_execution_time"] = fmt.Sprintf("%ds", secs)
	}
	return s
}

func (s *session) Close() error { return nil }

// Location is where Trino last said the session is.
func (s *session) Location() (catalog, schema string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.catalog, s.schema, true
}

// options renders the session for one request.
func (s *session) options(cb queryengine.Callbacks, onHeaders func(http.Header)) trinoclient.ExecuteOptions {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := trinoclient.ExecuteOptions{
		Catalog:            s.catalog,
		Schema:             s.schema,
		User:               s.spec.Identity.UserID, // empty: the service identity
		SessionProperties:  copyMap(s.properties),
		PreparedStatements: copyMap(s.prepared),
		Source:             "baleia",
		ClientTags:         []string{"baleia"},
		TraceToken:         s.spec.Tags.RequestID,
		OnHeaders:          onHeaders,
	}
	if s.spec.Tags.Source != "" {
		o.ClientTags = append(o.ClientTags, s.spec.Tags.Source)
	}
	// The workload class reaches Trino two ways: a client tag a resource-group
	// selector can match on, and the query_priority session property a
	// `query_priority` scheduling policy reads. Both are per request.
	if s.spec.Tags.Class != "" {
		o.ClientTags = append(o.ClientTags, "baleia.class="+string(s.spec.Tags.Class))
		// The Baleia catalog guard 0.10.0 denies every system session property
		// except query_max_* in a read-only session, so query_priority there
		// would fail the query with permission_denied before planning. The
		// client tag still routes it to its class (#527).
		if !s.spec.ReadOnly {
			if priority, ok := s.spec.Tags.Class.QueryPriority(); ok {
				if o.SessionProperties == nil {
					o.SessionProperties = map[string]string{}
				}
				o.SessionProperties["query_priority"] = strconv.Itoa(priority)
			}
		}
	}
	if s.spec.Tags.ExecutionID != "" {
		info, _ := json.Marshal(map[string]string{"execution_id": s.spec.Tags.ExecutionID})
		o.ClientInfo = string(info)
	}
	if s.spec.ReadOnly || s.spec.CatalogToken != "" || s.spec.Identity.UserID != "" {
		o.ExtraCredentials = map[string]string{}
	}
	if s.spec.ReadOnly {
		o.ExtraCredentials["baleia.mode"] = "readonly"
	}
	// Catalogs bound with iceberg.rest-catalog.session=USER hand this to their
	// catalog manager as the user's bearer token (#648).
	if s.spec.CatalogToken != "" {
		o.ExtraCredentials[catalogTokenCredential] = s.spec.CatalogToken
	}
	// The workspace catalog scope: the guard allows a user identity only the
	// catalogs listed here (ADR 0018 §5). The service identity sends none.
	if s.spec.Identity.UserID != "" {
		o.ExtraCredentials[scopeCredential] = strings.Join(s.spec.AllowedCatalogs, ",")
	}
	if cb.OnProgress != nil {
		o.OnProgress = func() { cb.OnProgress(queryengine.Progress{State: "RUNNING"}) }
	}
	return o
}

func copyMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// applyHeaders updates the session from a response. Identity is never taken
// from the engine (#92): X-Trino-Set-Authorization-User is ignored.
func (s *session) applyHeaders(h http.Header) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v := h.Get("X-Trino-Set-Catalog"); v != "" {
		s.catalog = v
	}
	if v := h.Get("X-Trino-Set-Schema"); v != "" {
		s.schema = v
	}
	for _, kv := range splitHeader(h.Values("X-Trino-Set-Session")) {
		if k, v, ok := strings.Cut(kv, "="); ok {
			s.properties[strings.TrimSpace(k)] = unescape(v)
		}
	}
	for _, k := range splitHeader(h.Values("X-Trino-Clear-Session")) {
		delete(s.properties, strings.TrimSpace(k))
	}
	for _, kv := range splitHeader(h.Values("X-Trino-Added-Prepare")) {
		if k, v, ok := strings.Cut(kv, "="); ok {
			s.prepared[strings.TrimSpace(k)] = unescape(v)
		}
	}
	for _, k := range splitHeader(h.Values("X-Trino-Deallocated-Prepare")) {
		delete(s.prepared, strings.TrimSpace(k))
	}
	if h.Get("X-Trino-Set-Authorization-User") != "" {
		s.engine.logger.Warn("trino asked to change the session user; ignored", "engine", s.engine.id)
	}
}

func splitHeader(values []string) []string {
	var out []string
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

func unescape(v string) string {
	if u, err := url.QueryUnescape(strings.TrimSpace(v)); err == nil {
		return u
	}
	return strings.TrimSpace(v)
}

// render refreshes the credentials and scope and renders the request. The
// caller holds execMu so the refresh and the build are one critical section.
func (s *session) render(ctx context.Context, cb queryengine.Callbacks) (trinoclient.ExecuteOptions, error) {
	if src := s.spec.CatalogTokenSource; src != nil {
		tok, err := src(ctx)
		if err != nil {
			return trinoclient.ExecuteOptions{}, err
		}
		s.spec.CatalogToken = tok
	}
	// Only a user identity carries a scope: the service identity sends no
	// baleia.catalogs, so refreshing it would be a wasted lookup that can also
	// abort the statement for nothing (a trusted session runs unscoped by
	// design). A revoked scope still stops the next statement for a user.
	if s.spec.Identity.UserID != "" {
		if src := s.spec.AllowedCatalogsSource; src != nil {
			scope, err := src(ctx)
			if err != nil {
				return trinoclient.ExecuteOptions{}, err
			}
			s.spec.AllowedCatalogs = scope
		}
	}
	return s.options(cb, s.applyHeaders), nil
}

// Execute runs one statement and streams it to sink as Arrow batches.
func (s *session) Execute(ctx context.Context, sql string, cb queryengine.Callbacks, sink queryengine.RecordSink) error {
	start := time.Now()
	var (
		batcher *arrowipc.Batcher
		began   bool
		sinkErr error
	)
	// Serialize the credential/scope refresh with the request build: a
	// concurrent Execute during a revocation must not build a request from a
	// stale scope (the Session contract runs statements one at a time; this is
	// defense in depth).
	s.execMu.Lock()
	opts, err := s.render(ctx, cb)
	s.execMu.Unlock()
	if err != nil {
		return err
	}
	opts.OnQueryID = func(id string) {
		if cb.OnStart != nil {
			cb.OnStart(queryengine.QueryHandle{EngineID: s.engine.id, QueryID: id})
		}
	}
	// What a write affected, apart from the rows it returned (#1209); nil when
	// Trino reports no count.
	var updated *int64
	opts.OnUpdateCount = func(n int64) { updated = &n }
	defer func() {
		if batcher != nil {
			batcher.Release()
		}
	}()
	emit := func(rec arrow.RecordBatch) error {
		if err := sink.Write(rec); err != nil {
			sinkErr = err
			return err
		}
		return nil
	}

	_, err = s.engine.client.ExecuteStream(ctx, sql, opts, func(cols []trinoclient.Column, rows [][]any) error {
		if batcher == nil && len(cols) > 0 {
			infos := make([]arrowipc.ColumnInfo, len(cols))
			for i, c := range cols {
				infos[i] = arrowipc.ColumnInfo{Name: c.Name, Type: c.Type}
			}
			b, err := arrowipc.NewBatcher(infos)
			if err != nil {
				return err
			}
			batcher = b
			if err := sink.Begin(b.Schema()); err != nil {
				sinkErr = err
				return err
			}
			began = true
		}
		if len(rows) == 0 {
			return nil
		}
		if batcher == nil {
			return fmt.Errorf("trino sent rows before columns")
		}
		return batcher.Append(rows, emit)
	})
	if sinkErr != nil {
		return sinkErr
	}
	if err != nil {
		return mapError(err)
	}
	if !began {
		// Statements without columns (SET, USE, DDL) still produce one result set.
		if err := sink.Begin(arrow.NewSchema(nil, nil)); err != nil {
			return err
		}
		return sink.End(queryengine.Stats{UpdateCount: updated, ElapsedMs: time.Since(start).Milliseconds()})
	}
	if err := batcher.Flush(emit); err != nil {
		if sinkErr != nil {
			return sinkErr
		}
		return err
	}
	return sink.End(queryengine.Stats{RowCount: batcher.RowCount(), UpdateCount: updated, ElapsedMs: time.Since(start).Milliseconds()})
}

// catalogTokenCredential is the extra credential the Iceberg REST client in
// Trino reads as the session's bearer token (iceberg.rest-catalog.session=USER).
const catalogTokenCredential = "token"

// scopeCredential is the extra credential the Baleia catalog guard reads as
// the workspace catalog scope (ADR 0018 §5).
const scopeCredential = "baleia.catalogs"
