package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/maltzsama/baleia/internal/api"
	"go.yaml.in/yaml/v3"
)

// bodyLimitStub counts what runs: the strict middleware stands in for auth,
// the operations for the handlers.
type bodyLimitStub struct {
	api.StrictServerInterface
	middleware, login, createWorkspace, importBundle int
}

func (s *bodyLimitStub) Login(context.Context, api.LoginRequestObject) (api.LoginResponseObject, error) {
	s.login++
	return api.Login401JSONResponse{UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.ErrorCodeUnauthorized, Message: "no"}}, nil
}

func (s *bodyLimitStub) CreateWorkspace(context.Context, api.CreateWorkspaceRequestObject) (api.CreateWorkspaceResponseObject, error) {
	s.createWorkspace++
	return nil, nil
}

func (s *bodyLimitStub) ImportSpaceBundle(context.Context, api.ImportSpaceBundleRequestObject) (api.ImportSpaceBundleResponseObject, error) {
	s.importBundle++
	return api.ImportSpaceBundle422JSONResponse{UnprocessableEntityJSONResponse: api.UnprocessableEntityJSONResponse{Code: api.ErrorCodeInvalidBundle, Message: "stub"}}, nil
}

func bodyLimitRouter(stub *bodyLimitStub, limit int64) http.Handler {
	strict := api.NewStrictHandlerWithOptions(stub, []api.StrictMiddlewareFunc{
		func(f api.StrictHandlerFunc, _ string) api.StrictHandlerFunc {
			return func(ctx context.Context, w http.ResponseWriter, r *http.Request, request any) (any, error) {
				stub.middleware++
				return f(ctx, w, r, request)
			}
		},
	}, api.StrictHTTPServerOptions{RequestErrorHandlerFunc: strictRequestError})
	router := chi.NewRouter()
	router.Route("/api/v1", func(r chi.Router) {
		r.Use(MaxRequestBody(limit))
		api.HandlerFromMux(strict, r)
	})
	return router
}

func jsonPadding(n int) string {
	return `{"email":"a@b.test","password":"` + strings.Repeat("x", n) + `"}`
}

func post(h http.Handler, path, body string, chunked bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if chunked {
		req.ContentLength = -1
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func wantPayloadTooLarge(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 (body %q)", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["code"] != "payload_too_large" {
		t.Fatalf("body = %q, want the payload_too_large code", rec.Body.String())
	}
}

// TestMaxRequestBodyUnauthenticated: an oversized body to the login route is
// refused before the handler or any middleware runs, whether the length is
// declared or streamed.
func TestMaxRequestBodyUnauthenticated(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		chunked bool
	}{{"declared length", false}, {"streamed", true}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			stub := &bodyLimitStub{}
			rec := post(bodyLimitRouter(stub, 1024), "/api/v1/auth/login", jsonPadding(4096), tt.chunked)
			wantPayloadTooLarge(t, rec)
			if stub.login != 0 || stub.middleware != 0 {
				t.Fatalf("handler ran: login=%d middleware=%d", stub.login, stub.middleware)
			}
		})
	}
}

// TestMaxRequestBodyAuthenticatedRoute: the same cap applies to a route behind
// the auth middleware, and a body under the cap goes through.
func TestMaxRequestBodyAuthenticatedRoute(t *testing.T) {
	t.Parallel()
	stub := &bodyLimitStub{}
	h := bodyLimitRouter(stub, 1024)
	wantPayloadTooLarge(t, post(h, "/api/v1/workspaces", `{"name":"`+strings.Repeat("x", 4096)+`"}`, true))
	if stub.createWorkspace != 0 || stub.middleware != 0 {
		t.Fatalf("handler ran on an oversized body: %d %d", stub.createWorkspace, stub.middleware)
	}
	post(h, "/api/v1/workspaces", `{"name":"ok"}`, false)
	if stub.middleware != 1 {
		t.Fatalf("middleware ran %d times for a small body, want 1", stub.middleware)
	}
	if stub.createWorkspace != 1 {
		t.Fatalf("handler ran %d times for a small body, want 1", stub.createWorkspace)
	}
}

// TestMaxRequestBodyLargeRoute: the bundle import accepts a body over the
// default cap, up to its own.
func TestMaxRequestBodyLargeRoute(t *testing.T) {
	t.Parallel()
	const path = "/api/v1/workspaces/00000000-0000-0000-0000-000000000002/spaces/00000000-0000-0000-0000-000000000001/import"
	stub := &bodyLimitStub{}
	h := bodyLimitRouter(stub, 1024)

	post(h, path, `{"pad":"`+strings.Repeat("x", 4096)+`"}`, true)
	if stub.importBundle != 1 {
		t.Fatalf("import handler ran %d times for a body over the default cap, want 1", stub.importBundle)
	}
	wantPayloadTooLarge(t, post(h, path, `{"pad":"`+strings.Repeat("x", 9*1024)+`"}`, true))
	if stub.importBundle != 1 {
		t.Fatalf("import handler ran on a body over its own cap")
	}
}

func TestBodyLimitFor(t *testing.T) {
	t.Parallel()
	if got := bodyLimitFor("/api/v1/auth/login", 100); got != 100 {
		t.Errorf("login cap = %d, want 100", got)
	}
	if got := bodyLimitFor("/api/v1/workspaces/00000000-0000-0000-0000-000000000002/spaces/s/import", 100); got != 800 {
		t.Errorf("import cap = %d, want 800", got)
	}
}

// TestLargeBodyRoutesMatchSpec keeps largeBodyRoutes equal to the operations
// whose request body is a free-form object in api/swagger.yaml: those have no
// size the spec can bound, so each needs a deliberate cap.
func TestLargeBodyRoutesMatchSpec(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../api/swagger.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	param := regexp.MustCompile(`\{[^}]+\}`)
	matched := map[int]bool{}
	var free int
	for path, ops := range spec.Paths {
		concrete := "/api/v1" + param.ReplaceAllString(path, "x")
		for method, v := range ops {
			op, ok := v.(map[string]any)
			if !ok {
				continue
			}
			body, _ := op["requestBody"].(map[string]any)
			content, _ := body["content"].(map[string]any)
			js, _ := content["application/json"].(map[string]any)
			schema, _ := js["schema"].(map[string]any)
			_, isRef := schema["$ref"]
			if schema == nil || isRef || schema["additionalProperties"] != true || schema["properties"] != nil {
				continue
			}
			free++
			found := false
			for i, route := range largeBodyRoutes {
				if route.pattern.MatchString(concrete) {
					found, matched[i] = true, true
				}
			}
			if !found {
				t.Errorf("%s %s takes a free-form body but is not in largeBodyRoutes", method, path)
			}
		}
	}
	if free == 0 {
		t.Fatal("no free-form request body found in the spec")
	}
	for i, route := range largeBodyRoutes {
		if !matched[i] {
			t.Errorf("largeBodyRoutes[%d] (%s) matches no free-form operation of the spec", i, route.pattern)
		}
	}
}
