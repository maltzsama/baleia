package flightsql

import (
	"context"
	"errors"

	"github.com/maltzsama/baleia/internal/queryengine"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func mapError(err error) error { return MapError(Kind, err) }

// MapError turns a gRPC failure into a typed error of the engine kind.
// Messages are never parsed: the code is the whole signal.
func MapError(kind string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return queryengine.NewError(queryengine.CodeCancelled, kind, "", "statement cancelled")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return queryengine.NewError(queryengine.CodeTimeout, kind, "", "statement timed out")
	}
	st, ok := status.FromError(err)
	if !ok {
		return queryengine.NewError(queryengine.CodeInternal, kind, "", err.Error())
	}
	native := st.Code().String()
	switch st.Code() {
	case codes.InvalidArgument:
		return queryengine.NewError(queryengine.CodeSyntax, kind, native, st.Message())
	case codes.NotFound, codes.OutOfRange:
		return queryengine.NewError(queryengine.CodeNotFound, kind, native, st.Message())
	case codes.PermissionDenied, codes.Unauthenticated:
		return queryengine.NewError(queryengine.CodePermission, kind, native, st.Message())
	case codes.DeadlineExceeded:
		return queryengine.NewError(queryengine.CodeTimeout, kind, native, st.Message())
	case codes.Canceled:
		return queryengine.NewError(queryengine.CodeCancelled, kind, native, st.Message())
	case codes.ResourceExhausted:
		return queryengine.NewError(queryengine.CodeResource, kind, native, st.Message())
	case codes.Unavailable:
		return queryengine.NewError(queryengine.CodeUnavailable, kind, native, st.Message())
	}
	return queryengine.NewError(queryengine.CodeInternal, kind, native, st.Message())
}
