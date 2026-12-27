package sqe_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/queryengine/sqe"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type failStage int

const (
	atPlan failStage = iota + 1
	atRead
	midStream
)

// failure is an error as tonic sends SQE's: the status, with the code in the
// metadata of the trailers. inHeader sends the metadata in the headers.
type failure struct {
	stage    failStage
	grpc     codes.Code
	sqe      string
	message  string
	inHeader bool
}

func (f failure) send(ctx context.Context) error {
	if f.sqe != "" {
		md := metadata.Pairs("x-sqe-error-code", f.sqe)
		if f.inHeader {
			_ = grpc.SendHeader(ctx, md)
		} else {
			_ = grpc.SetTrailer(ctx, md)
		}
	}
	return status.Error(f.grpc, f.message)
}

type counted struct {
	sink
	rows *int64
}

func (c counted) Write(rec arrow.RecordBatch) error {
	*c.rows += rec.NumRows()
	rec.Release()
	return nil
}

// failing runs f through a session and returns the engine's error.
func failing(t *testing.T, server *stub, s queryengine.Session, f failure) *queryengine.Error {
	t.Helper()
	server.failure = f
	var rows int64
	err := runWith(context.Background(), s, "FAIL", counted{rows: &rows})
	if f.stage == midStream && rows == 0 {
		t.Errorf("%+v: no rows before the failure", f)
	}
	var got *queryengine.Error
	if !errors.As(err, &got) {
		t.Fatalf("%+v: %v", f, err)
	}
	return got
}

// TestErrorCodes walks every code of SQE 0.59.1 with the gRPC status SQE sends
// it with, at each point a statement can fail.
func TestErrorCodes(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	s := open(t, e, st.user("oidc", userToken("codes")))
	tests := []struct {
		sqe  string
		grpc codes.Code
		want queryengine.ErrorCode
	}{
		{"SYNTAX_ERROR", codes.InvalidArgument, queryengine.CodeSyntax},
		{"PARSE_ERROR", codes.InvalidArgument, queryengine.CodeSyntax},
		{"SEMANTIC_ERROR", codes.InvalidArgument, queryengine.CodeSyntax},
		{"TYPE_MISMATCH", codes.InvalidArgument, queryengine.CodeSyntax},
		{"TABLE_NOT_FOUND", codes.NotFound, queryengine.CodeNotFound},
		{"COLUMN_NOT_FOUND", codes.InvalidArgument, queryengine.CodeNotFound},
		{"SCHEMA_NOT_FOUND", codes.NotFound, queryengine.CodeNotFound},
		{"CATALOG_NOT_FOUND", codes.NotFound, queryengine.CodeNotFound},
		{"VIEW_NOT_FOUND", codes.NotFound, queryengine.CodeNotFound},
		{"FUNCTION_NOT_FOUND", codes.NotFound, queryengine.CodeNotFound},
		{"INVALID_ARGUMENTS", codes.InvalidArgument, queryengine.CodeSyntax},
		{"DUPLICATE_TABLE", codes.AlreadyExists, queryengine.CodeAlreadyExists},
		{"DUPLICATE_COLUMN", codes.InvalidArgument, queryengine.CodeSyntax},
		{"DIVISION_BY_ZERO", codes.InvalidArgument, queryengine.CodeSyntax},
		{"INVALID_CAST", codes.InvalidArgument, queryengine.CodeSyntax},
		{"AUTHENTICATION_FAILED", codes.Unauthenticated, queryengine.CodeUserTokenExpired},
		{"ACCESS_DENIED", codes.PermissionDenied, queryengine.CodePermission},
		{"SESSION_EXPIRED", codes.Unauthenticated, queryengine.CodeUserTokenExpired},
		{"EXECUTION_FAILED", codes.Internal, queryengine.CodeInternal},
		{"QUERY_TIMEOUT", codes.DeadlineExceeded, queryengine.CodeTimeout},
		{"QUERY_CANCELLED", codes.Canceled, queryengine.CodeCancelled},
		{"RESOURCE_EXHAUSTED", codes.ResourceExhausted, queryengine.CodeResource},
		{"EXCEEDED_QUERY_MEMORY_LIMIT", codes.FailedPrecondition, queryengine.CodeResource},
		{"CATALOG_ERROR", codes.Internal, queryengine.CodeInternal},
		{"CATALOG_UNAVAILABLE", codes.Unavailable, queryengine.CodeUnavailable},
		{"CIRCUIT_BREAKER_OPEN", codes.FailedPrecondition, queryengine.CodeUnavailable},
		{"STORAGE_ERROR", codes.Unavailable, queryengine.CodeStorage},
		{"STORAGE_CREDENTIALS_UNAVAILABLE", codes.Unauthenticated, queryengine.CodeStorage},
		{"COMMIT_CONFLICT", codes.Aborted, queryengine.CodeConflict},
		{"AUTOCOMMIT_WRITE_CONFLICT", codes.FailedPrecondition, queryengine.CodeNotSupported},
		{"TRANSACTION_CONFLICT", codes.Aborted, queryengine.CodeConflict},
		{"NOT_SUPPORTED", codes.Unimplemented, queryengine.CodeNotSupported},
		{"GENERIC_INTERNAL_ERROR", codes.Internal, queryengine.CodeInternal},
	}
	if len(tests) != sqe.ErrorCodeCount {
		t.Errorf("%d codes tested, %d mapped", len(tests), sqe.ErrorCodeCount)
	}
	for _, tt := range tests {
		for _, stage := range []failStage{atPlan, atRead, midStream} {
			got := failing(t, server, s, failure{stage: stage, grpc: tt.grpc, sqe: tt.sqe, message: "refused"})
			if got.Code != tt.want || got.Native != tt.sqe || got.Status != tt.grpc.String() {
				t.Errorf("%s at %d = %s, native %q, status %q; want %s", tt.sqe, stage, got.Code, got.Native, got.Status, tt.want)
			}
		}
	}
}

func TestErrorsReadFromTheAnswer(t *testing.T) {
	t.Parallel()
	e, server, st := managedEngine(t)
	s := open(t, e, st.user("oidc", userToken("answers")))
	const (
		connect   = "Execution error: Failed to connect to worker http://sqe-dist-worker-1:50052: transport error"
		doGet     = "Execution error: Worker http://sqe-dist-worker-2:50052 do_get failed: status: Unavailable"
		stream    = "Worker https://10.1.2.3:50052 stream failed: broken pipe"
		notPinned = "Worker https://10.1.2.3:50052 do_get failed (principal_denied): Coordinator ticket-signing key not pinned yet; retry after the next heartbeat"
		tooMany   = "Query result exceeds maximum allowed rows (1007616 > 1000000). Use LIMIT."
		noBuild   = "Catalog 'finance' did not build for this session"
		notThere  = "unknown catalog 'x' in 3-part identifier; configured catalogs are [y]"
	)
	tests := []struct {
		name    string
		grpc    codes.Code
		sqe     string
		message string
		code    queryengine.ErrorCode
		native  string
	}{
		{"no code", codes.NotFound, "", "gone", queryengine.CodeNotFound, "NotFound"},
		{"unknown code", codes.ResourceExhausted, "BRAND_NEW", "full", queryengine.CodeResource, "BRAND_NEW"},
		{"not a code", codes.ResourceExhausted, "eyJhbGciOi.x", "full", queryengine.CodeResource, "ResourceExhausted"},
		{"worker unreachable", codes.Internal, "EXECUTION_FAILED", connect, queryengine.CodeWorkerLost, "EXECUTION_FAILED"},
		{"worker refused", codes.Internal, "EXECUTION_FAILED", doGet, queryengine.CodeWorkerLost, "EXECUTION_FAILED"},
		{"worker stream, no code", codes.Internal, "", stream, queryengine.CodeWorkerLost, "Internal"},
		{"worker that restarted", codes.Internal, "EXECUTION_FAILED", notPinned, queryengine.CodeWorkerLost, "EXECUTION_FAILED"},
		{"worker that refuses the coordinator", codes.Internal, "EXECUTION_FAILED", "Worker http://w:1 do_get failed (principal_denied): Invalid ticket signature", queryengine.CodeInternal, "EXECUTION_FAILED"},
		{"worker words of another code", codes.InvalidArgument, "SEMANTIC_ERROR", connect, queryengine.CodeSyntax, "SEMANTIC_ERROR"},
		{"worker words inside a message", codes.Internal, "EXECUTION_FAILED", "Cannot cast value '" + connect + "'", queryengine.CodeInternal, "EXECUTION_FAILED"},
		{"a name like a worker", codes.Internal, "EXECUTION_FAILED", "Execution error: Worker health do_get failed: x", queryengine.CodeInternal, "EXECUTION_FAILED"},
		{"another worker failure", codes.Internal, "EXECUTION_FAILED", "Execution error: Worker http://w:1 do_get exceeded 30s rpc timeout", queryengine.CodeInternal, "EXECUTION_FAILED"},
		{"worker's own fault", codes.ResourceExhausted, "RESOURCE_EXHAUSTED", "Worker http://w:1 do_get failed (resource_exhausted): full", queryengine.CodeResource, "RESOURCE_EXHAUSTED"},
		{"row limit", codes.Internal, "EXECUTION_FAILED", tooMany, queryengine.CodeResource, "EXECUTION_FAILED"},
		{"row limit words inside", codes.Internal, "EXECUTION_FAILED", "bad value: " + tooMany, queryengine.CodeInternal, "EXECUTION_FAILED"},
		{"catalog did not build", codes.Internal, "CATALOG_ERROR", noBuild, queryengine.CodeNotFound, "CATALOG_ERROR"},
		{"unknown catalog", codes.Internal, "CATALOG_ERROR", notThere, queryengine.CodeNotFound, "CATALOG_ERROR"},
		{"catalog words inside", codes.Internal, "CATALOG_ERROR", "table " + noBuild, queryengine.CodeInternal, "CATALOG_ERROR"},
	}
	for _, tt := range tests {
		for _, stage := range []failStage{atPlan, atRead, midStream} {
			got := failing(t, server, s, failure{stage: stage, grpc: tt.grpc, sqe: tt.sqe, message: tt.message})
			if strings.Contains(got.Message, "://") && !strings.Contains(tt.name, "inside") && tt.sqe != "SEMANTIC_ERROR" {
				t.Errorf("%s at %d: %q shows a worker's address", tt.name, stage, got.Message)
			}
			if got.Code != tt.code || got.Native != tt.native {
				t.Errorf("%s at %d = %s, native %q (%s); want %s, %q", tt.name, stage, got.Code, got.Native, got.Message, tt.code, tt.native)
			}
			if tt.code == queryengine.CodeWorkerLost && (strings.Contains(got.Error(), "http") || strings.Contains(got.Error(), "50052")) {
				t.Errorf("%s shows the worker's address: %v", tt.name, got)
			}
		}
	}
	got := failing(t, server, s, failure{stage: atPlan, grpc: codes.Internal, sqe: "STORAGE_ERROR", message: "x", inHeader: true})
	if got.Code != queryengine.CodeStorage {
		t.Errorf("code sent in the headers = %s, want storage_error", got.Code)
	}
}

func TestErrorsCarryNoSecrets(t *testing.T) {
	t.Parallel()
	server, cfg := serve(t)
	var log bytes.Buffer
	e, err := sqe.Spec(dialect.NewRegistry().MustGet(dialect.SQE), signer(t), slog.New(slog.NewTextHandler(&log, nil))).Factory(context.Background(),
		queryengine.EngineRow{IdentityMode: queryengine.IdentityPerUser}, cfg, dialer(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	token := userToken("secret")
	s := open(t, e, queryengine.SessionSpec{AllowedCatalogs: []string{"lake"}, CatalogToken: token})
	secrets := []string{signature(token), "AKIAIOSFODNN7EXAMPLE", "ASIAIOSFODNN7EXAMPLE", "deadbeefsignature", "sessiontoken123", "azuresig123", "googsig456"}
	message := "key " + secrets[1] + " and " + secrets[2] + " at https://b.s3/o?X-Amz-Signature=" + secrets[3] +
		"&X-Amz-Security-Token=" + secrets[4] + " https://a.blob/o?sv=1&sig=" + secrets[5] + " https://g/o?X-Goog-Signature=" + secrets[6] + " by " + token
	for _, f := range []failure{
		{grpc: codes.Unavailable, sqe: "STORAGE_ERROR", message: message},
		{grpc: codes.Internal, sqe: "EXECUTION_FAILED", message: "Failed to connect to worker http://w:1: " + message},
	} {
		for _, stage := range []failStage{atPlan, atRead, midStream} {
			f.stage = stage
			got := failing(t, server, s, f)
			for _, secret := range secrets {
				if strings.Contains(got.Error(), secret) {
					t.Errorf("%s at %d shows %s: %v", f.sqe, stage, secret, got)
				}
			}
			if f.sqe == "STORAGE_ERROR" && !strings.Contains(got.Message, "https://b.s3/o?X-Amz-Signature=[redacted]&") {
				t.Errorf("the rest of the message is lost: %s", got.Message)
			}
		}
	}
	// The log keeps the worker's address, and no secret.
	if !strings.Contains(log.String(), "http://w:1") {
		t.Errorf("log without the worker: %s", log.String())
	}
	for _, secret := range secrets {
		if strings.Contains(log.String(), secret) {
			t.Errorf("log shows %s", secret)
		}
	}
}

// TestScopeCheckIgnoresSQECodes: the check decides by the gRPC status, so
// SQE's codes on its refusals change nothing.
func TestScopeCheckIgnoresSQECodes(t *testing.T) {
	t.Parallel()
	server, cfg := serve(t)
	server.codes = map[codes.Code]string{codes.Unauthenticated: "AUTHENTICATION_FAILED", codes.NotFound: "CATALOG_ERROR"}
	built, err := spec(t).Factory(context.Background(), queryengine.EngineRow{IdentityMode: queryengine.IdentityPerUser}, cfg, dialer(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = built.Close() })
	e, ok := built.(*sqe.Engine)
	if !ok {
		t.Fatalf("engine is a %T", built)
	}
	if verdict, err := e.CheckScope(context.Background(), userToken("alice"), []string{"lake"}); verdict != sqe.ScopeApplied || err != nil {
		t.Errorf("CheckScope = %v, %v; want applied", verdict, err)
	}
}
