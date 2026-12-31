package queryengine

import (
	"context"
	"errors"
	"fmt"
)

// ErrorCode is the bounded set of failures an engine reports
// (docs/adr/0008). The API maps codes to responses; native messages never
// cross the API boundary.
type ErrorCode string

const (
	CodeSyntax       ErrorCode = "syntax"
	CodeNotFound     ErrorCode = "not_found"
	CodePermission   ErrorCode = "permission_denied"
	CodeTimeout      ErrorCode = "timeout"
	CodeCancelled    ErrorCode = "cancelled"
	CodeResource     ErrorCode = "resource_exhausted"
	CodeUnavailable  ErrorCode = "engine_unavailable"
	CodeReadOnly     ErrorCode = "read_only_unsupported"
	CodeConflict     ErrorCode = "conflict" // serialization/deadlock — never retried automatically
	CodeScopeMissing ErrorCode = "catalog_scope_missing"
	CodeInternal     ErrorCode = "internal"
	CodeStorage      ErrorCode = "storage_error"
	// CodeAlreadyExists refuses creating something that is there, which
	// running again does not change, unlike CodeConflict.
	CodeAlreadyExists ErrorCode = "already_exists"
	CodeNotSupported  ErrorCode = "not_supported"
	// CodeWorkerLost is a node of a distributed engine stopping mid-statement.
	CodeWorkerLost ErrorCode = "worker_lost"
	// CodeDataPoliciesUnenforced is a catalog withheld from an engine that does
	// not apply the data policies (ADR 0028, ADR 0033).
	CodeDataPoliciesUnenforced ErrorCode = "data_policies_unenforced"
)

// Why an engine reached per user refuses a principal (ADR 0032).
//
//nolint:gosec // G101: names of refusals, not credentials.
const (
	CodeUserSignInRequired      ErrorCode = "user_sign_in_required"
	CodeUserTokenExpired        ErrorCode = "user_token_expired"
	CodeUserTokenClientMismatch ErrorCode = "user_token_client_mismatch"
	CodeUserTokenUnsupported    ErrorCode = "user_token_unsupported"
)

var userTokenRefusals = map[ErrorCode]string{
	CodeUserSignInRequired:      "sign in with an account of the identity provider to run queries on this engine",
	CodeUserTokenExpired:        "there is no usable identity-provider token; sign in again",
	CodeUserTokenClientMismatch: "the access token was not issued to the OAuth client of the sign-in provider",
	CodeUserTokenUnsupported:    "the identity provider must issue access tokens that are JWTs with sub and jti claims",
}

// Error is a typed engine failure. Message is safe to log; Native is the
// engine's own code (SQLSTATE, Trino errorName, …). Line and Column are the
// 1-based position the engine reported inside the statement it was sent, both
// 0 when it reported none: the position is never worked out from Message.
type Error struct {
	Code    ErrorCode
	Message string
	Engine  string
	Native  string
	// Status is the transport's own status, set by an engine whose Native may
	// hold a code of its own instead.
	Status string
	Line   int
	Column int
}

func (e *Error) Error() string {
	if e.Native != "" {
		return fmt.Sprintf("%s: %s (%s %s)", e.Code, e.Message, e.Engine, e.Native)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Is matches another *Error by code, so errors.Is(err, &Error{Code: c}) works.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// NewError builds an *Error.
func NewError(code ErrorCode, engine, native, msg string) *Error {
	return &Error{Code: code, Message: msg, Engine: engine, Native: native}
}

// NewUserTokenError refuses a per-user engine; code is one of the CodeUser
// reasons.
func NewUserTokenError(code ErrorCode, engine string) *Error {
	return NewError(code, engine, "", userTokenRefusals[code])
}

// WithPosition returns the error with the position the engine reported. A line
// without a column, or either below 1, is no position and leaves it unset.
func (e *Error) WithPosition(line, column int) *Error {
	if line >= 1 && column >= 1 {
		e.Line, e.Column = line, column
	}
	return e
}

// LineColumn turns a 1-based character offset into sql into its 1-based line
// and column, counted in characters, as engines report them. ok is false when
// the offset is outside sql, so no position is made up.
func LineColumn(sql string, offset int) (line, column int, ok bool) {
	if offset < 1 {
		return 0, 0, false
	}
	line, column = 1, 1
	n := 1
	for _, r := range sql {
		if n == offset {
			return line, column, true
		}
		if r == '\n' {
			line++
			column = 1
		} else {
			column++
		}
		n++
	}
	// An offset just past the end is where a statement that stops too early
	// went wrong.
	if n == offset {
		return line, column, true
	}
	return 0, 0, false
}

// PositionOf returns the position of an engine error, ok false when it has none.
func PositionOf(err error) (line, column int, ok bool) {
	var e *Error
	if errors.As(err, &e) && e.Line >= 1 && e.Column >= 1 {
		return e.Line, e.Column, true
	}
	return 0, 0, false
}

// CodeOf returns the code of an engine error, CodeCancelled for a cancelled
// context, CodeTimeout for an expired one, and CodeInternal for anything else.
func CodeOf(err error) ErrorCode {
	var e *Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &e):
		return e.Code
	case errors.Is(err, context.Canceled):
		return CodeCancelled
	case errors.Is(err, context.DeadlineExceeded):
		return CodeTimeout
	}
	return CodeInternal
}

// ErrCancelUnsupported is returned by Cancel on engines whose CancelScope is
// in_process.
var ErrCancelUnsupported = errors.New("cancel by handle is not supported by this engine")

// ErrKindNotRegistered means no adapter registered the engine's kind.
var ErrKindNotRegistered = errors.New("engine kind not registered")
