package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/bindings"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/execscope"
	"github.com/maltzsama/baleia/internal/queryengine"
	"google.golang.org/grpc/codes"
)

// The bindings of an engine that follows a connection (ADR 0032): the store
// creates them, a user asks the engine whether it has the catalog, and an
// administrator takes one off the engine or puts it back.

// engineCatalogTimeout bounds one question to an engine, sign-in included.
const engineCatalogTimeout = 30 * time.Second

var errNameNotBindable = errors.New("the catalog's warehouse is not the binding's name")

// engineHasCatalog asks the binding's engine, as the caller, whether it has the
// catalog. It does not depend on what the caller may read in it. An error means
// that the answer is not known.
func (h *CatalogHandlers) engineHasCatalog(ctx context.Context, b db.CatalogBinding) (bool, error) {
	if h.engines == nil {
		return false, errors.New("no engine is available")
	}
	ctx, cancel := context.WithTimeout(ctx, engineCatalogTimeout)
	defer cancel()
	engine, err := h.engines.Get(ctx, b.EngineID)
	if err != nil {
		return false, fmt.Errorf("get the engine: %w", err)
	}
	caller := callerID(ctx)
	user, err := h.trinoIdentityFor(ctx, caller)
	if err != nil {
		return false, fmt.Errorf("identify the caller: %w", err)
	}
	quoted, err := engine.Dialect().QuoteIdent(b.EngineCatalogName)
	if err != nil {
		return false, fmt.Errorf("quote the catalog name: %w", err)
	}
	// Not SHOW CATALOGS: SQE answers it from the scope itself.
	_, err = queryengine.CollectStringsWith(ctx, engine, queryengine.SessionSpec{
		Identity: queryengine.Identity{UserID: user, Principal: idString(caller)},
		AllowedCatalogsSource: execscope.ForCatalog(b.EngineCatalogName, func(ctx context.Context) bool {
			return h.dataPolicies.PolicyWithheld(ctx)(uuid.UUID(b.CatalogID.Bytes))
		}),
		ReadOnly: true,
		Timeout:  engineCatalogTimeout,
		Tags:     queryengine.Tags{Source: "catalog_check", RequestID: middleware.GetReqID(ctx)},
	}, engine.Dialect().PreviewSQL(quoted+".information_schema.schemata", 1), 1, queryengine.Callbacks{})
	if err == nil {
		return true, nil
	}
	// The status tells a missing catalog from a result that is gone.
	var e *queryengine.Error
	if errors.As(err, &e) && e.Code == queryengine.CodeNotFound && e.Status == codes.Internal.String() {
		return false, nil
	}
	return false, err
}

// unknownAnswer is the code and message of a check that could not run. An
// engine's own message can name other catalogs, so only Baleia's are shown.
func unknownAnswer(err error) (code, message string) {
	if errors.Is(err, execscope.ErrWithheld) {
		return string(ErrorCodeDataPoliciesUnenforced), "the catalog, or one on the same warehouse, has data policies this engine does not apply, so it is not asked about it"
	}
	message = "the engine could not say whether it has the catalog"
	var e *queryengine.Error
	if errors.As(err, &e) && e.Native == "" {
		message = e.Message
	}
	return string(queryengine.CodeOf(err)), message
}

// checkFollowingBinding is the sync of a binding of a following engine: it
// asks the engine and records the answer. A withheld catalog is not asked
// about: the question would put it in the signed scope.
func (h *CatalogHandlers) checkFollowingBinding(ctx context.Context, ev audit.Event, b db.CatalogBinding) (SyncCatalogBindingResponseObject, error) {
	if h.dataPolicies.PolicyWithheld(ctx)(uuid.UUID(b.CatalogID.Bytes)) {
		out := h.bindingResponse(ctx, b, "")
		code, message := unknownAnswer(execscope.ErrWithheld)
		out.LastErrorCode, out.LastErrorMessage = &code, &message
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return SyncCatalogBinding409JSONResponse(out), nil
	}
	present, err := h.engineHasCatalog(ctx, b)
	if err == nil {
		connector := "iceberg"
		if err := h.queries.UpsertEngineCatalogObservation(ctx, db.UpsertEngineCatalogObservationParams{
			EngineID: b.EngineID, CatalogName: b.EngineCatalogName, Mode: b.Mode, Connector: &connector, Absent: !present,
		}); err != nil {
			return nil, fmt.Errorf("record the engine's catalog: %w", err)
		}
		h.catalogCache.Clear()
	}
	// The engine may take long to answer: the binding is shown as it is now.
	current, readErr := h.topology.Binding(ctx, b.ID)
	if errors.Is(readErr, db.ErrNoRows) {
		return SyncCatalogBinding404JSONResponse{NotFoundJSONResponse: bindingNotFound()}, nil
	}
	if readErr != nil {
		return nil, fmt.Errorf("read the binding again: %w", readErr)
	}
	out := h.bindingResponse(ctx, current, "")
	if err != nil {
		code, message := unknownAnswer(err)
		h.logger.WarnContext(ctx, "catalog not checked on the engine", "binding_id", b.ID.String(), "code", code, "err", err)
		out.LastErrorCode, out.LastErrorMessage = &code, &message
		h.audited(ctx, ev.Failed(audit.ReasonEngineError))
		return SyncCatalogBinding409JSONResponse(out), nil
	}
	if !present {
		h.audited(ctx, ev.Failed(audit.ReasonEngineError))
		return SyncCatalogBinding409JSONResponse(out), nil
	}
	h.audited(ctx, ev.Allowed())
	return SyncCatalogBinding200JSONResponse(out), nil
}

// setFollowingBinding takes a catalog off a following engine, or puts it
// back. It writes only the binding: the engine is not called.
func (h *CatalogHandlers) setFollowingBinding(ctx context.Context, ev audit.Event, cur db.CatalogBinding, t bindingTarget, body UpdateBindingRequest) (UpdateCatalogBindingResponseObject, error) {
	var fields []FieldError
	if body.EngineCatalogName != nil {
		fields = append(fields, FieldError{Field: "engine_catalog_name", Code: FieldCodeNotAllowed})
	}
	if body.ExtraProps != nil {
		fields = append(fields, FieldError{Field: "extra_props", Code: FieldCodeNotAllowed})
	}
	if fields != nil {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return UpdateCatalogBinding422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields(
			"only enabled can be changed: the engine takes the rest from the catalog", fields...,
		)}, nil
	}
	updated := cur
	var txErr error
	if body.Enabled != nil {
		enabled := *body.Enabled
		txErr = h.inTx(ctx, func(qtx db.Querier) error {
			// Every catalog write takes this lock first; after it, one may have
			// renamed or removed the binding. Data policies do not refuse it:
			// they are a matter of the catalog scope (ADR 0032).
			if err := qtx.LockCatalogConnection(ctx, t.catalog.ConnectionID); err != nil {
				return err
			}
			b, err := qtx.GetBinding(ctx, cur.ID)
			if err != nil {
				return err
			}
			state := bindings.StateDisabled
			if enabled {
				state = bindings.StateActive
			}
			if enabled && !b.Enabled {
				cat, err := qtx.GetCatalogByID(ctx, t.catalog.ID)
				if err != nil {
					return err
				}
				// A binding that was off can hold an older name, which is
				// another catalog's to reach.
				if cat.WarehouseName() != b.EngineCatalogName {
					return errNameNotBindable
				}
			}
			updated, err = qtx.UpdateBinding(ctx, db.UpdateBindingParams{
				ID: b.ID, EngineCatalogName: b.EngineCatalogName, Connector: b.Connector, ExtraProps: b.ExtraProps,
				Enabled: enabled, LifecycleState: state,
				FromStates: []string{bindings.StateActive, bindings.StateDisabled, bindings.StateError},
			})
			return err
		})
	}
	switch {
	case errors.Is(txErr, errNameNotBindable):
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateCatalogBinding409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{
			Code:    ErrorCodeNameInUse,
			Message: "the catalog cannot take its warehouse name on this engine: another catalog holds it, or this one is disabled",
		}}, nil
	case errors.Is(txErr, db.ErrNoRows):
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return UpdateCatalogBinding409JSONResponse{ConflictJSONResponse: concurrentChange(db.CatalogBinding{})}, nil
	case txErr != nil:
		return nil, fmt.Errorf("update binding: %w", txErr)
	}
	h.catalogCache.Clear()
	h.audited(ctx, ev.Allowed())
	return UpdateCatalogBinding200JSONResponse(h.bindingResponse(ctx, updated, "")), nil
}
