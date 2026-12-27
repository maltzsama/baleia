package api

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/metadata"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/fake"
)

// functionsEngine lists one function and records how the session was opened.
type functionsEngine struct {
	queryengine.Engine
	identity string
	openErr  error
	specs    []queryengine.SessionSpec
	deadline time.Duration
}

func (e *functionsEngine) Dialect() queryengine.Dialect {
	return dialect.NewRegistry().MustGet(dialect.SQE)
}

func (e *functionsEngine) Capabilities() queryengine.Capabilities {
	return queryengine.Capabilities{IdentityModes: []string{e.identity}}
}

func (e *functionsEngine) OpenSession(ctx context.Context, spec queryengine.SessionSpec) (queryengine.Session, error) {
	e.specs = append(e.specs, spec)
	if d, ok := ctx.Deadline(); ok {
		e.deadline = time.Until(d)
	}
	if e.openErr != nil {
		return nil, e.openErr
	}
	return functionsSession{}, nil
}

type functionsSession struct{}

func (functionsSession) Close() error { return nil }

func (functionsSession) Execute(_ context.Context, _ string, _ queryengine.Callbacks, sink queryengine.RecordSink) error {
	b := array.NewStringBuilder(memory.DefaultAllocator)
	defer b.Release()
	b.Append("abs")
	col := b.NewArray()
	defer col.Release()
	schema := arrow.NewSchema([]arrow.Field{{Name: "Function Name", Type: arrow.BinaryTypes.String}}, nil)
	return sink.Write(array.NewRecordBatch(schema, []arrow.Array{col}, 1))
}

type functionsFixture struct {
	*metaFixture
	engine *functionsEngine
}

func newFunctionsFixture(t *testing.T, identity string) *functionsFixture {
	t.Helper()
	f := &functionsFixture{metaFixture: newMetaFixture(t), engine: &functionsEngine{Engine: fake.New(fake.Options{}), identity: identity}}
	f.h.CatalogHandlers.engines = fixedEngines{f.engine}
	f.h.functionsCache = newCache[[]metadata.FunctionReference](nil, "functions", time.Hour)
	return f
}

func (f *functionsFixture) list(t *testing.T, user string) ListMetadataFunctionsResponseObject {
	t.Helper()
	res, err := f.h.ListMetadataFunctions(f.as(user), ListMetadataFunctionsRequestObject{
		Id: f.ws, Params: ListMetadataFunctionsParams{CatalogId: f.lake},
	})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestListMetadataFunctions_AsTheCaller(t *testing.T) {
	t.Parallel()
	f := newFunctionsFixture(t, queryengine.IdentityPerUser)
	if _, ok := f.list(t, f.owner).(ListMetadataFunctions200JSONResponse); !ok || len(f.engine.specs) != 1 {
		t.Fatalf("not listed: %d sessions", len(f.engine.specs))
	}
	spec := f.engine.specs[0]
	if spec.Identity.Principal != f.owner || spec.Identity.UserID == "" || !spec.ReadOnly || spec.AllowedCatalogsSource == nil {
		t.Fatalf("spec = %+v", spec)
	}
	scope, err := spec.AllowedCatalogsSource(context.Background())
	if err != nil || !slices.Equal(scope, []string{"lake_t"}) {
		t.Errorf("scope = %v, %v; want lake_t", scope, err)
	}
	if f.engine.deadline <= 0 || f.engine.deadline > functionsTimeout {
		t.Errorf("deadline = %v", f.engine.deadline)
	}
}

func TestListMetadataFunctions_AsTheConnection(t *testing.T) {
	t.Parallel()
	f := newFunctionsFixture(t, "connection")
	f.list(t, f.owner)
	if len(f.engine.specs) != 1 {
		t.Fatalf("sessions = %d", len(f.engine.specs))
	}
	if spec := f.engine.specs[0]; spec.Identity != (queryengine.Identity{}) || spec.AllowedCatalogsSource != nil || spec.AllowedCatalogs != nil {
		t.Errorf("spec = %+v, want no caller and no scope", spec)
	}
	f = newFunctionsFixture(t, "connection")
	f.engine.openErr = queryengine.NewUserTokenError(queryengine.CodeUserSignInRequired, "x")
	if res, ok := f.list(t, f.owner).(ListMetadataFunctions422JSONResponse); !ok || res.Code != ErrorCodeEngineUnavailable {
		t.Errorf("response = %+v, want engine_unavailable", res)
	}
}

func TestListMetadataFunctions_Failures(t *testing.T) {
	t.Parallel()
	f := newFunctionsFixture(t, queryengine.IdentityPerUser)
	for want, err := range map[ErrorCode]error{
		ErrorCodeUserSignInRequired: queryengine.NewUserTokenError(queryengine.CodeUserSignInRequired, "sqe"),
		ErrorCodeUserTokenExpired:   queryengine.NewUserTokenError(queryengine.CodeUserTokenExpired, "sqe"),
		ErrorCodePermissionDenied:   queryengine.NewError(queryengine.CodePermission, "sqe", "", "secret"),
		ErrorCodeTimeout:            queryengine.NewError(queryengine.CodeTimeout, "sqe", "", "secret"),
		ErrorCodeEngineUnavailable:  queryengine.NewError(queryengine.CodeUnavailable, "sqe", "", "secret"),
	} {
		f.engine.openErr = err
		res, ok := f.list(t, f.owner).(ListMetadataFunctions422JSONResponse)
		if !ok || res.Code != want || res.Message == "secret" {
			t.Errorf("%v: response = %+v, want %s", err, res, want)
		}
	}
	f.engine.openErr = nil
	if _, ok := f.list(t, f.owner).(ListMetadataFunctions200JSONResponse); !ok {
		t.Error("a failure was cached")
	}
}

func TestListMetadataFunctions_Cache(t *testing.T) {
	t.Parallel()
	for identity, sessions := range map[string]int{"connection": 1, queryengine.IdentityPerUser: 2} {
		f := newFunctionsFixture(t, identity)
		f.list(t, f.owner)
		f.list(t, f.owner)
		if got := len(f.engine.specs); got != sessions {
			t.Errorf("%s: %d sessions for two lists, want %d", identity, got, sessions)
		}
	}
	f := newFunctionsFixture(t, queryengine.IdentityPerUser)
	f.list(t, f.owner)
	f.engine.openErr = queryengine.NewUserTokenError(queryengine.CodeUserTokenExpired, "sqe")
	if res, ok := f.list(t, f.owner).(ListMetadataFunctions422JSONResponse); !ok || res.Code != ErrorCodeUserTokenExpired {
		t.Errorf("after the sign-in ended: %+v, want a refusal", res)
	}
}

func TestListMetadataFunctions_CacheNeedsAccess(t *testing.T) {
	t.Parallel()
	f := newFunctionsFixture(t, "connection")
	f.list(t, f.owner)
	res, err := f.h.ListMetadataFunctions(f.as(f.stranger), ListMetadataFunctionsRequestObject{
		Id: f.strangerWS, Params: ListMetadataFunctionsParams{CatalogId: f.lake, BindingId: &f.binding},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.(ListMetadataFunctions404JSONResponse); !ok {
		t.Errorf("another workspace got %T, want 404", res)
	}
	if res, err := f.h.ListMetadataFunctions(f.as(f.stranger), ListMetadataFunctionsRequestObject{
		Id: f.ws, Params: ListMetadataFunctionsParams{CatalogId: f.lake},
	}); err == nil {
		if _, ok := res.(ListMetadataFunctions200JSONResponse); ok {
			t.Error("a stranger read the workspace's cached list")
		}
	}
}
