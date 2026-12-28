package queryengine

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"go.opentelemetry.io/otel/trace"
)

// managed wraps an engine built by the Manager. It enforces the read-only rule
// for every engine and keeps the instance open until its sessions close after
// it is retired.
type managed struct {
	Engine
	version             time.Time
	identityMode        string
	credentialsReadOnly bool
	// creds fills a session's CatalogToken; nil leaves it empty.
	creds CatalogCredentials
	// standalone instances (Guard) close their engine on Close; the
	// Manager's instances live until retired.
	standalone bool

	mu       sync.Mutex
	sessions int
	retired  bool
	closed   bool
}

// OpenSession refuses a read-only session on an engine that cannot enforce it,
// unless the connection asserts read-only credentials (docs/adr/0011). It
// never downgrades silently.
func (m *managed) OpenSession(ctx context.Context, spec SessionSpec) (_ Session, err error) {
	ctx, span := tracer().Start(ctx, "engine.open_session",
		trace.WithAttributes(attrKind.String(m.Kind()), attrReadOnly.Bool(spec.ReadOnly)))
	defer func() {
		failSpan(span, err)
		span.End()
	}()
	// The read-only assertion speaks of the connection's account, which a
	// per-user engine does not use.
	assertedReadOnly := m.credentialsReadOnly && m.identityMode != IdentityPerUser
	if spec.ReadOnly && m.Capabilities().ReadOnly != ReadOnlyEnforced && !assertedReadOnly {
		return nil, NewError(CodeReadOnly, m.Kind(), "",
			"this engine cannot enforce a read-only session and its connection does not assert read-only credentials")
	}
	// A user-identity session must carry its workspace catalog scope: without
	// it a missing call site would run with no reach at all, and the guard
	// would deny every catalog. The service identity (no UserID) is exempt.
	if spec.Identity.UserID != "" && spec.AllowedCatalogs == nil && spec.AllowedCatalogsSource == nil {
		return nil, NewError(CodeScopeMissing, m.Kind(), "", "a user session needs a catalog scope")
	}
	m.mu.Lock()
	if m.retired || m.closed {
		m.mu.Unlock()
		return nil, NewError(CodeUnavailable, m.Kind(), "", "engine instance was replaced; get it again from the manager")
	}
	m.sessions++
	m.mu.Unlock()

	spec.CatalogToken, spec.CatalogTokenSource = "", nil
	if source := m.tokenSource(spec); source != nil {
		if spec.CatalogToken, err = source(ctx); err != nil {
			m.sessionDone()
			return nil, err
		}
		spec.CatalogTokenSource = source
	}
	s, err := m.Engine.OpenSession(ctx, spec)
	if err != nil {
		m.sessionDone()
		return nil, err
	}
	return &managedSession{Session: s, owner: m}, nil
}

// tokenSource yields the session's CatalogToken, nil when it gets none. A
// per-user engine takes the principal's own token or refuses: CatalogToken may
// answer with the connection account's, which can reach more than the person.
func (m *managed) tokenSource(spec SessionSpec) func(context.Context) (string, error) {
	creds, engineID, kind := m.creds, m.ID(), m.Kind()
	switch {
	case m.identityMode == IdentityPerUser:
		return func(ctx context.Context) (token string, err error) {
			if creds != nil {
				token, err = creds.UserToken(ctx, spec)
			}
			if err == nil && token == "" {
				err = NewUserTokenError(CodeUserSignInRequired, kind)
			}
			return token, err
		}
	case creds != nil:
		return func(ctx context.Context) (string, error) { return creds.CatalogToken(ctx, engineID, spec) }
	}
	return nil
}

// ExpressionTypes asks the adapter to type exprs over table. It opens no
// session, so the catalog token is taken here, for the table's catalog and no
// user.
func (m *managed) ExpressionTypes(ctx context.Context, table, exprs []string) ([]string, error) {
	typer, ok := As[ExpressionTyper](m.Engine)
	if !ok {
		return nil, NewError(CodeNotSupported, m.Kind(), "", "the engine cannot type expressions")
	}
	var spec SessionSpec
	if len(table) > 0 {
		spec.Catalog = table[0]
	}
	token := ""
	if source := m.tokenSource(spec); source != nil {
		var err error
		if token, err = source(ctx); err != nil {
			return nil, fmt.Errorf("catalog token: %w", err)
		}
	}
	return typer.ExpressionTypes(ctx, token, table, exprs)
}

// SessionToken is the token that a session of spec on e would carry, "" for an
// engine that gets none. It refuses as OpenSession does.
func SessionToken(ctx context.Context, e Engine, spec SessionSpec) (string, error) {
	if m, ok := As[*managed](e); ok {
		if source := m.tokenSource(spec); source != nil {
			return source(ctx)
		}
	}
	return "", nil
}

// ProxyClient delegates to a Trino engine; other kinds report no proxy.
func (m *managed) ProxyClient() (string, *http.Client) {
	if p, ok := m.Engine.(TrinoProxy); ok {
		return p.ProxyClient()
	}
	return "", nil
}

func (m *managed) sessionDone() {
	m.mu.Lock()
	m.sessions--
	closeNow := m.retired && m.sessions == 0 && !m.closed
	if closeNow {
		m.closed = true
	}
	m.mu.Unlock()
	if closeNow {
		_ = m.Engine.Close()
	}
}

// retire marks the instance replaced: it closes now when idle, else when its
// last session closes.
func (m *managed) retire() {
	m.mu.Lock()
	m.retired = true
	closeNow := m.sessions == 0 && !m.closed
	if closeNow {
		m.closed = true
	}
	m.mu.Unlock()
	if closeNow {
		_ = m.Engine.Close()
	}
}

// Close is a no-op for the Manager's instances, which it retires itself.
func (m *managed) Close() error {
	if m.standalone {
		return m.Engine.Close()
	}
	return nil
}

// Guard applies the generic rules the Manager applies to every engine (today
// the read-only rule) to an engine built outside it, such as in tests and the
// conformance suite.
func Guard(e Engine, credentialsReadOnly bool) Engine {
	return &managed{Engine: e, credentialsReadOnly: credentialsReadOnly, standalone: true}
}

type managedSession struct {
	Session
	owner *managed
	once  sync.Once
}

// Execute runs the statement inside an engine.execute span that records how
// many rows and result sets it returned (#380).
func (s *managedSession) Execute(ctx context.Context, sql string, cb Callbacks, sink RecordSink) error {
	ctx, span := tracer().Start(ctx, "engine.execute", trace.WithAttributes(attrKind.String(s.owner.Kind())))
	defer span.End()
	counted := &countingSink{RecordSink: sink}
	err := s.Session.Execute(ctx, sql, cb, counted)
	span.SetAttributes(attrRows.Int64(counted.rows), attrResultSets.Int(counted.sets))
	failSpan(span, err)
	return err
}

// Location is that of the adapter's session, when it knows one.
func (s *managedSession) Location() (catalog, schema string, ok bool) {
	if l, located := s.Session.(SessionLocator); located {
		return l.Location()
	}
	return "", "", false
}

func (s *managedSession) Close() error {
	err := s.Session.Close()
	s.once.Do(s.owner.sessionDone)
	return err
}

// Unwrap returns the adapter behind the wrapper.
func (m *managed) Unwrap() Engine { return m.Engine }
