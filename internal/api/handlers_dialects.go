package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

const (
	// engineVersionTTL is how long an engine's reported version is reused.
	engineVersionTTL = 5 * time.Minute
	// engineVersionTimeout bounds asking an engine for its version, so a list
	// never waits long on an unreachable engine (failures are cached too).
	engineVersionTimeout = 2 * time.Second
	// describeParallelism bounds how many engines a list describes at once:
	// cold version lookups overlap instead of adding up.
	describeParallelism = 8
	// maxSplitSQL is SplitStatementsRequest.sql's maxLength, in characters.
	maxSplitSQL = 1 << 20
)

// describeEngines describes every engine, in order, at most
// describeParallelism at a time.
func (h *core) describeEngines(ctx context.Context, engines []db.Engine) []Engine {
	out := make([]Engine, len(engines))
	inParallel(len(engines), func(i int) { out[i] = h.describeEngine(ctx, engines[i]) })
	return out
}

// inParallel calls fn for every index below n, at most describeParallelism at
// a time.
func inParallel(n int, fn func(int)) {
	sem := make(chan struct{}, describeParallelism)
	var wg sync.WaitGroup
	for i := range n {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			fn(i)
		})
	}
	wg.Wait()
}

func dialectToPublic(d dialect.Dialect) *EngineDialect {
	return &EngineDialect{Name: d.Name(), FormatterLanguage: d.FormatterLanguage(), CodemirrorBase: d.CodeMirrorBase()}
}

func capabilitiesToPublic(c queryengine.Capabilities) *EngineCapabilities {
	modes := make([]EngineCapabilitiesIdentityModes, 0, len(c.IdentityModes))
	for _, m := range c.IdentityModes {
		modes = append(modes, EngineCapabilitiesIdentityModes(m))
	}
	out := &EngineCapabilities{
		Dialect:             c.Dialect,
		IdentityModes:       modes,
		ReadOnly:            EngineCapabilitiesReadOnly(c.ReadOnly),
		SupportsCancel:      c.SupportsCancel,
		Transactions:        c.Transactions,
		MultipleResultSets:  c.MultipleResultSets,
		MultipleCatalogs:    c.MultipleCatalogs,
		NamespaceDepth:      c.NamespaceDepth,
		SessionSchema:       c.SessionSchema,
		SupportsExplain:     c.SupportsExplain,
		SupportsTimeTravel:  c.SupportsTimeTravel,
		SupportsCatalogDdl:  c.SupportsCatalogDDL,
		Monitoring:          c.Monitoring,
		IcebergMaintenance:  c.IcebergMaintenance,
		ArrowNative:         c.ArrowNative,
		MaxIdentifierLength: c.MaxIdentifierLength,
		IdentifierCase:      EngineCapabilitiesIdentifierCase(c.IdentifierCase),
	}
	if c.CancelScope != "" {
		scope := EngineCapabilitiesCancelScope(c.CancelScope)
		out.CancelScope = &scope
	}
	return out
}

// engineProbe is the cached result of reaching an engine: its reported
// version (nil when unknown) and the health recorded by that probe (#110).
type engineProbe struct {
	Version *string
	Health  EngineHealth
}

// describeEngine is an engine row with its dialect, connection, catalog count
// and, when its adapter is available and the engine enabled, its capabilities,
// version and health.
func (h *core) describeEngine(ctx context.Context, e db.Engine) Engine {
	out := engineToPublic(e)
	if acts := h.engineActions(ctx, e.ID); acts != nil {
		out.AllowedActions = &acts
	}
	rt := h.engineRuntime(ctx, e)
	out.Dialect = rt.Dialect
	out.Capabilities = rt.Capabilities
	out.Version = rt.Probe.Version
	out.Health = &rt.Probe.Health
	if conn, err := h.topology.Connection(ctx, e.ConnectionID); err == nil {
		out.Connection = &EngineConnectionRef{Id: openapi_types.UUID(conn.ID.Bytes), Name: conn.Name}
		readOnly := conn.CredentialsReadOnly
		out.CredentialsReadOnly = &readOnly
	}
	if bindings, err := h.topology.BindingsOfEngine(ctx, e.ID); err == nil {
		seen := make(map[[16]byte]struct{}, len(bindings))
		for _, b := range bindings {
			seen[b.CatalogID.Bytes] = struct{}{}
		}
		n := len(seen)
		out.CatalogCount = &n
	}
	return out
}

// engineRuntime is what an engine's adapter says about it: how to write its
// SQL, what it can do, and the last probe.
type engineRuntime struct {
	Dialect      *EngineDialect
	Capabilities *EngineCapabilities
	Probe        engineProbe
}

// engineRuntime fills what is known of e. Capabilities and version stay nil and
// health unknown when its adapter is not available.
func (h *core) engineRuntime(ctx context.Context, e db.Engine) engineRuntime {
	var out engineRuntime
	if d, ok := h.dialects.ForEngineKind(e.Kind); ok {
		out.Dialect = dialectToPublic(d)
	}
	now := time.Now()
	out.Probe.Health = EngineHealth{Status: "unknown", CheckedAt: &now}
	if h.engines == nil {
		return out
	}
	eng, err := h.engines.Get(ctx, e.ID)
	if err != nil {
		return out
	}
	out.Capabilities = capabilitiesToPublic(eng.Capabilities())
	out.Probe = h.engineProbeFor(ctx, e, eng)
	return out
}

// engineProbeFor probes the engine once per cache window. A failed version
// probe records the classified error code instead of a version, so the list
// can show health without another round trip.
func (h *core) engineProbeFor(ctx context.Context, e db.Engine, eng queryengine.Engine) engineProbe {
	key := hex.EncodeToString(e.ID.Bytes[:]) + "@" + e.UpdatedAt.Time.String()
	if h.versionCache != nil {
		if v, ok := h.versionCache.Get(key); ok {
			return v
		}
	}
	now := time.Now()
	out := engineProbe{Health: EngineHealth{Status: "unknown", CheckedAt: &now}}
	if v, ok := queryengine.As[queryengine.Versioner](eng); ok {
		vctx, cancel := context.WithTimeout(ctx, engineVersionTimeout)
		version, err := v.Version(vctx)
		cancel()
		if err == nil && version != "" {
			out.Version = &version
			out.Health.Status = "ok"
		} else if err != nil {
			code := classifyTestError(err)
			out.Health.Status = "unreachable"
			out.Health.ErrorCode = &code
		} else {
			out.Health.Status = "ok"
		}
	}
	if h.versionCache != nil {
		h.versionCache.Set(key, out)
	}
	return out
}

func dialectNotFound() NotFoundJSONResponse {
	return NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "dialect not found"}
}

// dialectETag is a strong validator of the dialect's whole document.
func dialectETag(body any) string {
	raw, _ := json.Marshal(body)
	sum := sha256.Sum256(raw)
	return `"` + hex.EncodeToString(sum[:12]) + `"`
}

// etagMatches implements If-None-Match: *, a list, and weak validators.
func etagMatches(header, etag string) bool {
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimPrefix(strings.TrimSpace(candidate), "W/")
		if candidate == "*" || candidate == etag {
			return true
		}
	}
	return false
}

func (h *CatalogHandlers) GetDialect(ctx context.Context, request GetDialectRequestObject) (GetDialectResponseObject, error) {
	if _, err := authz.PrincipalFromContext(ctx); err != nil {
		return GetDialect401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	d, ok := h.dialects.Get(request.Name)
	if !ok {
		return GetDialect404JSONResponse{NotFoundJSONResponse: dialectNotFound()}, nil
	}
	body := Dialect{
		Name: d.Name(), FormatterLanguage: d.FormatterLanguage(), CodemirrorBase: d.CodeMirrorBase(),
	}
	etag := dialectETag(body)
	if request.Params.IfNoneMatch != nil && etagMatches(*request.Params.IfNoneMatch, etag) {
		return GetDialect304Response{Headers: GetDialect304ResponseHeaders{ETag: etag}}, nil
	}
	return GetDialect200JSONResponse{
		Body:    body,
		Headers: GetDialect200ResponseHeaders{ETag: etag, CacheControl: "private, max-age=3600"},
	}, nil
}

// SplitStatements answers statement offsets in UTF-16 code units, the
// indices of the editor's JavaScript strings.
func (h *CatalogHandlers) SplitStatements(ctx context.Context, request SplitStatementsRequestObject) (SplitStatementsResponseObject, error) {
	if _, err := authz.PrincipalFromContext(ctx); err != nil {
		return SplitStatements401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	d, ok := h.dialects.Get(request.Name)
	if !ok {
		return SplitStatements404JSONResponse{NotFoundJSONResponse: dialectNotFound()}, nil
	}
	if request.Body == nil {
		return SplitStatements422JSONResponse{UnprocessableEntityJSONResponse: UnprocessableEntityJSONResponse{Code: ErrorCodeValidationError, Message: "sql is required"}}, nil
	}
	sql := request.Body.Sql
	if utf8.RuneCountInString(sql) > maxSplitSQL {
		return SplitStatements422JSONResponse{UnprocessableEntityJSONResponse: UnprocessableEntityJSONResponse{
			Code: ErrorCodeValidationError, Message: fmt.Sprintf("sql is longer than %d characters", maxSplitSQL),
		}}, nil
	}
	spans, err := d.Statements(sql)
	if err != nil {
		code := ErrorCodeInvalidSql
		if errors.Is(err, dialect.ErrDelimiter) {
			code = ErrorCodeUnsupportedSyntax
		}
		return SplitStatements422JSONResponse{UnprocessableEntityJSONResponse: UnprocessableEntityJSONResponse{Code: code, Message: err.Error()}}, nil
	}
	out := make([]StatementSpan, 0, len(spans))
	pos, units := 0, 0 // byte offset and the UTF-16 units before it
	advance := func(to int) int {
		for pos < to {
			r, size := utf8.DecodeRuneInString(sql[pos:])
			units += utf16.RuneLen(r)
			pos += size
		}
		return units
	}
	for _, s := range spans {
		start := advance(s.Start)
		out = append(out, StatementSpan{Start: start, End: advance(s.End)})
	}
	return SplitStatements200JSONResponse(out), nil
}

// ExplainSQL — POST /dialects/{name}/explain (#112): the dialect decides the
// statement; the client never prefixes EXPLAIN itself.
func (h *CatalogHandlers) ExplainSQL(ctx context.Context, request ExplainSQLRequestObject) (ExplainSQLResponseObject, error) {
	if _, err := authz.PrincipalFromContext(ctx); err != nil {
		return ExplainSQL401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	d, ok := h.dialects.Get(request.Name)
	if !ok {
		return ExplainSQL404JSONResponse{NotFoundJSONResponse: dialectNotFound()}, nil
	}
	if request.Body == nil || strings.TrimSpace(request.Body.Sql) == "" {
		return ExplainSQL422JSONResponse{UnprocessableEntityJSONResponse: UnprocessableEntityJSONResponse{Code: ErrorCodeValidationError, Message: "sql is required"}}, nil
	}
	sql := request.Body.Sql
	if utf8.RuneCountInString(sql) > maxSplitSQL {
		return ExplainSQL422JSONResponse{UnprocessableEntityJSONResponse: UnprocessableEntityJSONResponse{
			Code: ErrorCodeValidationError, Message: fmt.Sprintf("sql is longer than %d characters", maxSplitSQL),
		}}, nil
	}
	// Explain takes exactly one statement, split with the target dialect: the
	// execution splits a script and runs every statement, so anything after the
	// first would run for real behind the EXPLAIN (#1196).
	spans, err := d.Statements(sql)
	if err != nil {
		code := ErrorCodeInvalidSql
		if errors.Is(err, dialect.ErrDelimiter) {
			code = ErrorCodeUnsupportedSyntax
		}
		return ExplainSQL422JSONResponse{UnprocessableEntityJSONResponse: UnprocessableEntityJSONResponse{Code: code, Message: err.Error()}}, nil
	}
	if len(spans) != 1 {
		return ExplainSQL422JSONResponse{UnprocessableEntityJSONResponse: UnprocessableEntityJSONResponse{
			Code: ErrorCodeInvalidSql, Message: fmt.Sprintf("explain takes exactly one statement, got %d", len(spans)),
		}}, nil
	}
	explained, supported := d.ExplainSQL(spans[0].Text)
	if !supported {
		return ExplainSQL200JSONResponse{Supported: false}, nil
	}
	return ExplainSQL200JSONResponse{Supported: true, Sql: &explained}, nil
}

// GenerateViewSQL — POST /dialects/{name}/create-view (#1214): the dialect writes
// the CREATE VIEW, quoting the destination; nothing runs, and the person's own
// run (and the engine) decide whether the view may be created.
func (h *CatalogHandlers) GenerateViewSQL(ctx context.Context, request GenerateViewSQLRequestObject) (GenerateViewSQLResponseObject, error) {
	if _, err := authz.PrincipalFromContext(ctx); err != nil {
		return GenerateViewSQL401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	// The name is a dialect, or an engine kind: a person who cannot list engines
	// still knows the kind of the target they run on.
	d, ok := h.dialects.Get(request.Name)
	if !ok {
		d, ok = h.dialects.ForEngineKind(request.Name)
	}
	if !ok {
		return GenerateViewSQL404JSONResponse{NotFoundJSONResponse: dialectNotFound()}, nil
	}
	refuse := func(code ErrorCode, message string) GenerateViewSQLResponseObject {
		return GenerateViewSQL422JSONResponse{UnprocessableEntityJSONResponse: UnprocessableEntityJSONResponse{Code: code, Message: message}}
	}
	body := request.Body
	if body == nil || strings.TrimSpace(body.Sql) == "" {
		return refuse(ErrorCodeValidationError, "sql is required"), nil
	}
	if utf8.RuneCountInString(body.Sql) > maxSplitSQL {
		return refuse(ErrorCodeValidationError, fmt.Sprintf("sql is longer than %d characters", maxSplitSQL)), nil
	}
	if strings.TrimSpace(body.Name) == "" {
		return refuse(ErrorCodeValidationError, "name is required"), nil
	}
	var catalog string
	if body.Catalog != nil {
		catalog = *body.Catalog
	}
	var schema []string
	if body.Schema != nil {
		schema = *body.Schema
	}
	object, err := d.QualifyView(catalog, schema, body.Name)
	if err != nil {
		return refuse(ErrorCodeValidationError, err.Error()), nil
	}
	replace := body.Replace != nil && *body.Replace
	statement, err := d.CreateView(object, body.Sql, replace)
	switch {
	case errors.Is(err, dialect.ErrUnsupported):
		// A view or a replace the engine cannot do is an answer, not a failure.
		reason := ViewsUnsupported
		if replace {
			if _, plain := d.CreateView(object, "SELECT 1", false); plain == nil {
				reason = ReplaceUnsupported
			}
		}
		return GenerateViewSQL200JSONResponse{Supported: false, Reason: &reason}, nil
	case errors.Is(err, dialect.ErrDelimiter):
		return refuse(ErrorCodeUnsupportedSyntax, err.Error()), nil
	case err != nil:
		return refuse(ErrorCodeInvalidSql, err.Error()), nil
	}
	return GenerateViewSQL200JSONResponse{Supported: true, Sql: &statement, Object: &object}, nil
}
