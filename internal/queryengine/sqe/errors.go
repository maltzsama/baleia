package sqe

import (
	"errors"
	"regexp"

	"github.com/maltzsama/baleia/internal/queryengine"
	flightengine "github.com/maltzsama/baleia/internal/queryengine/flightsql"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

// errorCodeKey is the metadata that carries SQE's own error code.
const errorCodeKey = "x-sqe-error-code"

// errorCodes is every error code of SQE 0.59.1.
var errorCodes = map[string]queryengine.ErrorCode{
	"SYNTAX_ERROR":       queryengine.CodeSyntax,
	"PARSE_ERROR":        queryengine.CodeSyntax,
	"SEMANTIC_ERROR":     queryengine.CodeSyntax,
	"TYPE_MISMATCH":      queryengine.CodeSyntax,
	"INVALID_ARGUMENTS":  queryengine.CodeSyntax,
	"DIVISION_BY_ZERO":   queryengine.CodeSyntax,
	"INVALID_CAST":       queryengine.CodeSyntax,
	"DUPLICATE_COLUMN":   queryengine.CodeSyntax,
	"TABLE_NOT_FOUND":    queryengine.CodeNotFound,
	"COLUMN_NOT_FOUND":   queryengine.CodeNotFound,
	"SCHEMA_NOT_FOUND":   queryengine.CodeNotFound,
	"CATALOG_NOT_FOUND":  queryengine.CodeNotFound,
	"VIEW_NOT_FOUND":     queryengine.CodeNotFound,
	"FUNCTION_NOT_FOUND": queryengine.CodeNotFound,
	"DUPLICATE_TABLE":    queryengine.CodeAlreadyExists,
	// The catalog refused the user's token: a new sign-in is what renews it.
	"AUTHENTICATION_FAILED":       queryengine.CodeUserTokenExpired,
	"SESSION_EXPIRED":             queryengine.CodeUserTokenExpired,
	"ACCESS_DENIED":               queryengine.CodePermission,
	"QUERY_TIMEOUT":               queryengine.CodeTimeout,
	"QUERY_CANCELLED":             queryengine.CodeCancelled,
	"RESOURCE_EXHAUSTED":          queryengine.CodeResource,
	"EXCEEDED_QUERY_MEMORY_LIMIT": queryengine.CodeResource,
	"CATALOG_UNAVAILABLE":         queryengine.CodeUnavailable,
	"CIRCUIT_BREAKER_OPEN":        queryengine.CodeUnavailable,
	"STORAGE_ERROR":               queryengine.CodeStorage,
	// The server's own storage key: nothing the user signs in to or is granted.
	"STORAGE_CREDENTIALS_UNAVAILABLE": queryengine.CodeStorage,
	"COMMIT_CONFLICT":                 queryengine.CodeConflict,
	"TRANSACTION_CONFLICT":            queryengine.CodeConflict,
	// A write inside BEGIN: running it again inside fails the same way.
	"AUTOCOMMIT_WRITE_CONFLICT": queryengine.CodeNotSupported,
	"NOT_SUPPORTED":             queryengine.CodeNotSupported,
	"EXECUTION_FAILED":          queryengine.CodeInternal,
	"CATALOG_ERROR":             queryengine.CodeInternal,
	"GENERIC_INTERNAL_ERROR":    queryengine.CodeInternal,
}

// What SQE says only in words, each anchored at the start so that a name or a
// value of the user's inside another message does not match.
var (
	// A catalog the session does not have: reading, then some DDL.
	missingCatalog = regexp.MustCompile(`^(?:unknown catalog '|Catalog '[^']*' did not build for this session$)`)
	// A worker that was lost with no other to take over, or that restarted and
	// cannot take work before its first heartbeat.
	workerLost = regexp.MustCompile(`^(?:Execution error: )?(?:Failed to connect to worker https?://\S+: |Worker https?://\S+ (?:do_get|stream) failed(?:: | \(principal_denied\): Coordinator ticket-signing key not pinned yet))`)
	// The other failures of a worker keep their own text, without its address.
	workerAddress = regexp.MustCompile(`^((?:Execution error: |External error: )?)Worker https?://\S+ `)
	rowLimit      = regexp.MustCompile(`^(?:Execution error: )?Query result exceeds maximum allowed rows \(`)

	// Anything else is not a code, and is not shown.
	codeShape = regexp.MustCompile(`^[A-Z][A-Z_]{0,63}$`)

	// The signatures and keys of presigned URLs (S3, GCS, Azure) and AWS
	// access key ids. A secret access key alone has no shape to know it by.
	signedParam = regexp.MustCompile(`(?i)([?&](?:X-Amz-(?:Signature|Credential|Security-Token)|X-Goog-(?:Signature|Credential)|AWSAccessKeyId|Signature|sig)=)[^&\s"')]+`)
	accessKeyID = regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`)
)

// mapError types err by SQE's own code, from the metadata of the call, and by
// the gRPC status when there is none or Baleia does not know it.
func mapError(err error, md ...metadata.MD) error {
	mapped := flightengine.MapError(Kind, err)
	var e *queryengine.Error
	if !errors.As(mapped, &e) {
		return mapped
	}
	e.Message = redactStorage(e.Message)
	// Without a status this side failed, and no server code applies.
	if e.Native == "" {
		return mapped
	}
	e.Status = e.Native
	var native string
	for _, m := range md {
		if v := m.Get(errorCodeKey); len(v) > 0 && codeShape.MatchString(v[0]) {
			native = v[0]
			break
		}
	}
	if code, ok := errorCodes[native]; ok {
		e.Code = code
	}
	switch {
	case (native == "" || native == "CATALOG_ERROR") && e.Status == codes.Internal.String() && missingCatalog.MatchString(e.Message):
		e.Code = queryengine.CodeNotFound
	case native != "" && native != "EXECUTION_FAILED":
	case rowLimit.MatchString(e.Message):
		e.Code = queryengine.CodeResource
	case workerLost.MatchString(e.Message):
		e.Code, e.Message = queryengine.CodeWorkerLost, "a worker of the engine stopped during the query; run it again"
	}
	e.Message = workerAddress.ReplaceAllString(e.Message, "${1}A worker ")
	if native != "" {
		e.Native = native
	}
	return mapped
}

// redactStorage takes what is recognisably a storage secret out of msg.
func redactStorage(msg string) string {
	return accessKeyID.ReplaceAllString(signedParam.ReplaceAllString(msg, "${1}[redacted]"), "[redacted]")
}
