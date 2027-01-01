package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/temporal/workflows"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"go.temporal.io/sdk/client"
)

// regoToPublic converts a stored Rego draft.
func regoToPublic(d datapolicy.RegoDraft) CatalogDataPolicyRego {
	errs := make([]DataPolicyRegoError, 0, len(d.Errors))
	for _, e := range d.Errors {
		item := DataPolicyRegoError{Message: e.Message}
		if e.File != "" {
			file := e.File
			item.File = &file
		}
		if e.Line != 0 {
			line := e.Line
			item.Line = &line
		}
		if e.Column != 0 {
			col := e.Column
			item.Column = &col
		}
		errs = append(errs, item)
	}
	updatedBy := openapi_types.UUID(d.UpdatedBy)
	return CatalogDataPolicyRego{
		Package: d.Package, Policy: d.Policy, Tests: d.Tests,
		TestUser: d.TestUser, ProtectedSchema: d.ProtectedSchema, ProtectedTable: d.ProtectedTable,
		Validation: DataPolicyRegoValidation(d.Validation), Errors: errs,
		Version: d.Version, UpdatedAt: d.UpdatedAt, UpdatedBy: &updatedBy,
	}
}

func (h *DataPolicyHandlers) GetCatalogDataPolicyRego(ctx context.Context, request GetCatalogDataPolicyRegoRequestObject) (GetCatalogDataPolicyRegoResponseObject, error) {
	cat, _, _, err := h.dataPolicyCatalog(ctx, request.Id)
	if resp, done := catalogAccessResponse[GetCatalogDataPolicyRegoResponseObject](err,
		GetCatalogDataPolicyRego401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()},
		GetCatalogDataPolicyRego403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicies()},
		GetCatalogDataPolicyRego404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}},
	); done {
		return resp, nil
	}
	if err != nil {
		return nil, err
	}
	draft, err := h.policies.GetRego(ctx, uuid.UUID(cat.ID.Bytes))
	if errors.Is(err, datapolicy.ErrNotFound) {
		return GetCatalogDataPolicyRego404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "the catalog has no Rego"}}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetCatalogDataPolicyRego200JSONResponse(regoToPublic(draft)), nil
}

func (h *DataPolicyHandlers) PutCatalogDataPolicyRego(ctx context.Context, request PutCatalogDataPolicyRegoRequestObject) (PutCatalogDataPolicyRegoResponseObject, error) {
	ev := audit.Event{Action: audit.DataPolicyUpdate, ResourceType: "catalog", ResourceID: request.Id.String()}
	ctx = audit.WithAction(ctx, ev.Action)
	cat, _, principal, err := h.dataPolicyCatalog(ctx, request.Id)
	if resp, done := catalogAccessResponse[PutCatalogDataPolicyRegoResponseObject](err,
		PutCatalogDataPolicyRego401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()},
		PutCatalogDataPolicyRego403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicies()},
		PutCatalogDataPolicyRego404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}},
	); done {
		return resp, nil
	}
	if err != nil {
		return nil, err
	}
	if refusal, refused := h.dataPoliciesRefusal(); refused {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return PutCatalogDataPolicyRego409JSONResponse{ConflictJSONResponse: refusal}, nil
	}
	if request.Body == nil {
		return PutCatalogDataPolicyRego422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "a body is required")}, nil
	}
	var fields []FieldError
	for _, f := range []struct{ name, value string }{
		{"policy", request.Body.Policy}, {"test_user", request.Body.TestUser},
		{"protected_schema", request.Body.ProtectedSchema}, {"protected_table", request.Body.ProtectedTable},
	} {
		if strings.TrimSpace(f.value) == "" {
			fields = append(fields, FieldError{Field: f.name, Code: FieldCodeRequired})
		}
	}
	if len(fields) > 0 {
		h.audited(ctx, ev.Failed(audit.ReasonValidation))
		return PutCatalogDataPolicyRego422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields("the Rego, its test user and protected table are required", fields...)}, nil
	}
	tests := ""
	if request.Body.Tests != nil {
		tests = *request.Body.Tests
	}
	draft := datapolicy.RegoDraft{
		CatalogID: uuid.UUID(cat.ID.Bytes), Package: datapolicy.RegoPackage(cat.Name),
		Policy: request.Body.Policy, Tests: tests,
		TestUser: request.Body.TestUser, ProtectedSchema: request.Body.ProtectedSchema, ProtectedTable: request.Body.ProtectedTable,
		UpdatedBy: uuid.UUID(principal.UserID.Bytes),
	}
	if request.Body.Version != nil {
		draft.Version = *request.Body.Version
	}
	saved, err := h.policies.SaveRego(ctx, draft)
	if errors.Is(err, datapolicy.ErrVersionConflict) {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return PutCatalogDataPolicyRego409JSONResponse{ConflictJSONResponse: ConflictJSONResponse{
			Code: ErrorCodeVersionConflict, Message: "the Rego draft changed since it was read; read it again",
		}}, nil
	}
	if err != nil {
		return nil, err
	}
	h.validateRego(ctx, uuid.UUID(cat.ID.Bytes), saved.Version)
	if updated, err := h.policies.GetRego(ctx, uuid.UUID(cat.ID.Bytes)); err == nil {
		saved = updated
	}
	h.audited(ctx, ev.Allowed())
	return PutCatalogDataPolicyRego200JSONResponse(regoToPublic(saved)), nil
}

// validateRego runs the worker's check of the saved draft version and waits for
// it. The API never runs OPA; a failure leaves the draft pending (the worker
// records the outcome if it finishes).
func (h *DataPolicyHandlers) validateRego(ctx context.Context, catalogID uuid.UUID, version int64) {
	if h.temporalClient == nil {
		return
	}
	run, err := h.temporalClient.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:        fmt.Sprintf("data-policy-rego-%s-%d", catalogID, version),
		TaskQueue: "baleia-task-queue",
	}, workflows.DataPolicyRegoWorkflow, workflows.DataPolicyRegoInput{CatalogID: catalogID.String(), Version: version})
	if err != nil {
		h.logger.WarnContext(ctx, "start the Rego validation", "catalog_id", catalogID, "err", err)
		return
	}
	if run == nil {
		return
	}
	waitCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := run.Get(waitCtx, nil); err != nil {
		h.logger.WarnContext(ctx, "the Rego validation did not finish", "catalog_id", catalogID, "err", err)
	}
}

// DeleteCatalogDataPolicyRego discards a catalog's hosted Rego draft, so the
// catalog returns to the form.
func (h *DataPolicyHandlers) DeleteCatalogDataPolicyRego(ctx context.Context, request DeleteCatalogDataPolicyRegoRequestObject) (DeleteCatalogDataPolicyRegoResponseObject, error) {
	ev := audit.Event{Action: audit.DataPolicyDelete, ResourceType: "catalog", ResourceID: request.Id.String()}
	ctx = audit.WithAction(ctx, ev.Action)
	cat, _, _, err := h.dataPolicyCatalog(ctx, request.Id)
	if resp, done := catalogAccessResponse[DeleteCatalogDataPolicyRegoResponseObject](err,
		DeleteCatalogDataPolicyRego401JSONResponse{UnauthorizedJSONResponse: dataPolicyUnauthorized()},
		DeleteCatalogDataPolicyRego403JSONResponse{ForbiddenJSONResponse: forbiddenDataPolicies()},
		DeleteCatalogDataPolicyRego404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "catalog not found"}},
	); done {
		return resp, nil
	}
	if err != nil {
		return nil, err
	}
	if refusal, refused := h.dataPoliciesRefusal(); refused {
		h.audited(ctx, ev.Failed(audit.ReasonConflict))
		return DeleteCatalogDataPolicyRego409JSONResponse{ConflictJSONResponse: refusal}, nil
	}
	if err := h.policies.DeleteRego(ctx, uuid.UUID(cat.ID.Bytes)); err != nil {
		return nil, err
	}
	h.audited(ctx, ev.Allowed())
	return DeleteCatalogDataPolicyRego204Response{}, nil
}
