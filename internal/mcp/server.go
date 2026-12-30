// Package mcp exposes Baleia's governed metadata and query execution over the
// Model Context Protocol (#58). Every tool call goes through the
// agentpolicy.Gate and the same in-process strict-server handlers the UI uses;
// the package never reaches the database, engines or object storage directly.
package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/maltzsama/baleia/internal/agentauth"
	"github.com/maltzsama/baleia/internal/agentpolicy"
	"github.com/maltzsama/baleia/internal/api"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/results"
	"github.com/maltzsama/baleia/internal/version"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// Outcome is what the audit hook needs to know about one tool invocation
// (#61). Args are intentionally absent: SQL lives in query_executions.
type Outcome struct {
	Allowed     bool
	Reason      agentpolicy.ReasonCode
	Rows        int64
	Truncated   bool
	Duration    time.Duration
	ExecutionID string
	Err         error
}

// Hooks receives every tool invocation. #58 installs NopHooks; #61 installs the
// audit recorder.
type Hooks interface {
	OnToolCall(ctx context.Context, c agentpolicy.Call, o Outcome)
}

// NopHooks discards tool-call outcomes.
type NopHooks struct{}

// OnToolCall implements Hooks.
func (NopHooks) OnToolCall(context.Context, agentpolicy.Call, Outcome) {}

// Server is the MCP HTTP surface.
type Server struct {
	logger   *slog.Logger
	handlers *api.API
	gate     *agentpolicy.Gate
	tokens   agentauth.Store
	hooks    Hooks
	origins  map[string]bool
	sdk      *mcpsdk.Server
	http     http.Handler
}

// New builds the MCP server. allowedOrigins is empty by default, which rejects
// any request carrying an Origin header (native MCP clients do not send one).
func New(logger *slog.Logger, h *api.API, gate *agentpolicy.Gate, tokens agentauth.Store, hooks Hooks, allowedOrigins []string) *Server {
	logger = cmp.Or(logger, slog.New(slog.DiscardHandler))
	if hooks == nil {
		hooks = NopHooks{}
	}
	s := &Server{
		logger:   logger,
		handlers: h,
		gate:     gate,
		tokens:   tokens,
		hooks:    hooks,
		origins:  make(map[string]bool, len(allowedOrigins)),
	}
	for _, o := range allowedOrigins {
		if o != "" {
			s.origins[o] = true
		}
	}
	s.sdk = mcpsdk.NewServer(&mcpsdk.Implementation{Name: "baleia", Version: version.Version}, nil)
	s.registerTools()

	stream := mcpsdk.NewStreamableHTTPHandler(
		func(*http.Request) *mcpsdk.Server { return s.sdk },
		&mcpsdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true, Logger: logger},
	)
	s.http = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.authorize(w, r) {
			return
		}
		stream.ServeHTTP(w, r)
	})
	return s
}

// Handler is the http.Handler mounted at /mcp.
func (s *Server) Handler() http.Handler { return s.http }

// InProcessClient connects an in-memory MCP client to this server (#62). Tool
// calls run through the same SDK server, gate and audit hooks as an HTTP agent;
// the caller must put the assistant principal in the context passed to
// CallTool.
func (s *Server) InProcessClient(ctx context.Context) (*mcpsdk.ClientSession, error) {
	serverTransport, clientTransport := mcpsdk.NewInMemoryTransports()
	if _, err := s.sdk.Connect(ctx, serverTransport, nil); err != nil {
		return nil, err
	}
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "baleia-assistant", Version: version.Version}, nil)
	return client.Connect(ctx, clientTransport, nil)
}

// authorize validates the Origin (when present) and the agent bearer token,
// then puts the agent principal in the request context. The MCP SDK passes the
// request context to tool handlers, so the in-process API calls see it.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" && !s.origins[origin] {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return false
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	}
	raw := bearer(r)
	if raw == "" {
		unauthorized(w)
		return false
	}
	ident, err := agentauth.Authenticate(r.Context(), s.tokens, raw)
	if err != nil {
		var ae *agentauth.AuthError
		if errors.As(err, &ae) {
			s.logger.InfoContext(r.Context(), "agent token rejected", "prefix", ae.Prefix, "reason", ae.Reason)
		}
		unauthorized(w)
		return false
	}
	*r = *r.WithContext(auth.WithAgentPrincipal(r.Context(), ident.OwnerID.String(), ident.AgentID.String()))
	*r = *r.WithContext(audit.WithAuthMethod(r.Context(), audit.AuthAgentToken))
	return true
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	return ""
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="baleia-mcp"`)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

// dispatch is the one path every tool goes through: gate → handler → hook.
func (s *Server) dispatch(ctx context.Context, call agentpolicy.Call, run func(context.Context, agentpolicy.Effective) (any, error)) (*mcpsdk.CallToolResult, any, error) {
	start := time.Now()
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return toolError("unauthorized", "agent principal missing")
	}
	dec, err := s.gate.Check(ctx, p, call)
	if err != nil {
		return toolError("internal", "policy evaluation failed")
	}
	if !dec.Allowed {
		s.hooks.OnToolCall(ctx, call, Outcome{Allowed: false, Reason: dec.Reason, Duration: time.Since(start)})
		return refused(dec)
	}
	out, err := run(ctx, dec.Effective)
	if err != nil {
		s.hooks.OnToolCall(ctx, call, Outcome{Allowed: true, Err: err, Duration: time.Since(start)})
		if errors.Is(err, api.ErrResultsPolicyChanged) {
			return toolError(string(api.ErrorCodeResultsPolicyChanged), api.ErrResultsPolicyChanged.Error())
		}
		if errors.Is(err, api.ErrResultsExpired) {
			return toolError(string(api.ErrorCodeResultsExpired), api.ErrResultsExpired.Error())
		}
		return toolError("internal", err.Error())
	}
	rows, truncated := summarize(out)
	o := Outcome{Allowed: true, Rows: rows, Truncated: truncated, Duration: time.Since(start)}
	if call.Tool == agentpolicy.ToolRunQuery {
		if m, ok := out.(map[string]any); ok {
			if id, ok := m["execution_id"].(openapi_types.UUID); ok {
				o.ExecutionID = id.String()
			}
		}
	}
	s.hooks.OnToolCall(ctx, call, o)
	return &mcpsdk.CallToolResult{}, out, nil
}

func summarize(out any) (int64, bool) {
	if r, ok := out.(results.Result); ok {
		return r.RowCount, r.Truncated
	}
	return 0, false
}

func refused(dec agentpolicy.Decision) (*mcpsdk.CallToolResult, any, error) {
	errObj := map[string]any{"code": "refused", "reason": string(dec.Reason), "detail": dec.Detail}
	if dec.RetryAfter > 0 {
		errObj["retry_after_seconds"] = max(1, int(math.Ceil(dec.RetryAfter.Seconds())))
	}
	return errorResult(errObj)
}

func toolError(code, detail string) (*mcpsdk.CallToolResult, any, error) {
	return errorResult(map[string]any{"code": code, "detail": detail})
}

// errorResult builds an error result that carries its own payload. The SDK
// drops the handler's output for an error result (v1.9.0), so the structured
// content and its text fallback are set here, where the agent can read them.
func errorResult(errObj map[string]any) (*mcpsdk.CallToolResult, any, error) {
	out := map[string]any{"error": errObj}
	res := &mcpsdk.CallToolResult{IsError: true, StructuredContent: out}
	if raw, err := json.Marshal(out); err == nil {
		res.Content = []mcpsdk.Content{&mcpsdk.TextContent{Text: string(raw)}}
	}
	return res, out, nil
}
