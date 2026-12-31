package activities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/opavalidator"
)

// dataPolicyRegoStore is the part of the data policy store Rego validation
// reads and writes; *repo.DataPolicies implements it.
type dataPolicyRegoStore interface {
	GetRego(ctx context.Context, catalogID uuid.UUID) (datapolicy.RegoDraft, error)
	RecordRegoValidation(ctx context.Context, catalogID uuid.UUID, version int64, validation datapolicy.Validation, errs []datapolicy.RegoError) error
	ListSubjectSources(ctx context.Context) ([]datapolicy.SubjectSource, error)
}

// SetDataPolicyRegoStore wires the store whose Rego drafts are validated.
func (a *Activities) SetDataPolicyRegoStore(s dataPolicyRegoStore) { a.regoStore = s }

// SetOPAValidator wires the OPA validator service client (ADR 0034).
func (a *Activities) SetOPAValidator(c *opavalidator.Client) { a.opaValidator = c }

// ValidateDataPolicyRegoParams names the draft version the API saved.
type ValidateDataPolicyRegoParams struct {
	CatalogID string `json:"catalog_id"`
	Version   int64  `json:"version"`
}

// ValidateDataPolicyRego checks a catalog's hosted Rego with the OPA validator
// service: the strict check, the tests next to the policy, and Baleia's checks
// of ADR 0033 with the test user on the protected table (a filter or a mask,
// and a wrong-shape answer closes). The outcome is recorded on the draft.
func ValidateDataPolicyRego(ctx context.Context, p ValidateDataPolicyRegoParams) error {
	a := defaultActivities
	if a.regoStore == nil || a.opaValidator == nil {
		return errors.New("hosted Rego validation is not configured")
	}
	catalogID, err := uuid.Parse(p.CatalogID)
	if err != nil {
		return fmt.Errorf("catalog id: %w", err)
	}
	draft, err := a.regoStore.GetRego(ctx, catalogID)
	if errors.Is(err, datapolicy.ErrNotFound) || (err == nil && draft.Version != p.Version) {
		return nil // superseded by a newer save
	}
	if err != nil {
		return fmt.Errorf("read the Rego draft: %w", err)
	}
	errs := []datapolicy.RegoError{}
	// A policy that never ends is stopped and refused with that reason.
	handle := func(err error) (bool, []datapolicy.RegoError) {
		if errors.Is(err, context.DeadlineExceeded) {
			return true, []datapolicy.RegoError{{Message: "the Rego check timed out"}}
		}
		return false, nil
	}

	check, err := a.opaValidator.Check(ctx, opavalidator.CheckRequest{
		Package: draft.Package, Policy: draft.Policy, Tests: draft.Tests,
	})
	if err != nil {
		ok, timedOut := handle(err)
		if !ok {
			return fmt.Errorf("check: %w", err)
		}
		errs = append(errs, timedOut...)
	} else {
		errs = append(errs, regoErrors(check.Errors)...)
	}

	if len(errs) == 0 {
		tests, err := a.opaValidator.Test(ctx, opavalidator.TestRequest{Policy: draft.Policy, Tests: draft.Tests})
		if err != nil {
			ok, timedOut := handle(err)
			if !ok {
				return fmt.Errorf("test: %w", err)
			}
			errs = append(errs, timedOut...)
		} else {
			errs = append(errs, regoErrors(tests.Errors)...)
			for _, result := range tests.Results {
				if result.Pass {
					continue
				}
				msg := fmt.Sprintf("test %s failed", result.Name)
				if result.Error != "" {
					msg += ": " + result.Error
				}
				errs = append(errs, datapolicy.RegoError{File: result.File, Line: result.Line, Column: result.Column, Message: msg})
			}
		}
	}

	if len(errs) == 0 {
		evalErrs, err := a.checkRegoAccess(ctx, draft)
		if err != nil {
			ok, timedOut := handle(err)
			if !ok {
				return err
			}
			errs = append(errs, timedOut...)
		} else {
			errs = append(errs, evalErrs...)
		}
	}

	validation := datapolicy.ValidationValid
	if len(errs) > 0 {
		validation = datapolicy.ValidationInvalid
	}
	return a.regoStore.RecordRegoValidation(ctx, catalogID, draft.Version, validation, errs)
}

func regoErrors(in []opavalidator.Error) []datapolicy.RegoError {
	out := make([]datapolicy.RegoError, 0, len(in))
	for _, e := range in {
		out = append(out, datapolicy.RegoError{File: e.File, Line: e.Line, Column: e.Column, Message: e.Message})
	}
	return out
}

// checkRegoAccess runs Baleia's ADR 0033 check on the catalog's Rego: the test
// user on the protected table gets a row filter or a column mask, and an
// answer of the wrong shape closes.
func (a *Activities) checkRegoAccess(ctx context.Context, draft datapolicy.RegoDraft) ([]datapolicy.RegoError, error) {
	if draft.TestUser == "" || draft.ProtectedSchema == "" || draft.ProtectedTable == "" {
		return []datapolicy.RegoError{{Message: "test_user, protected_schema and protected_table are required to check the Rego"}}, nil
	}
	cat, err := a.store.GetCatalogByID(ctx, db.UUID{Bytes: draft.CatalogID, Valid: true})
	if err != nil {
		return nil, fmt.Errorf("read the catalog: %w", err)
	}
	catalogName := string(cat.Name)
	column := ""
	if tableID, err := a.store.GetMetadataTableByName(ctx, db.GetMetadataTableByNameParams{
		CatalogID: cat.ID, Namespace: []string{draft.ProtectedSchema}, Name: draft.ProtectedTable,
	}); err == nil {
		if cols, err := a.store.ListMetadataColumns(ctx, tableID); err == nil && len(cols) > 0 {
			column = cols[0].Name
		}
	}
	var sources []datapolicy.SubjectSource
	if a.regoStore != nil {
		sources, err = a.regoStore.ListSubjectSources(ctx)
		if err != nil {
			return nil, fmt.Errorf("build the subject map: %w", err)
		}
	}
	mode := "uuid"
	if a.cfg != nil && a.cfg.TrinoUserIdentity != "" {
		mode = a.cfg.TrinoUserIdentity
	}
	subjects := datapolicy.Subjects(mode, sources)
	data, err := json.Marshal(map[string]any{
		"tags": map[string]any{},
		"baleia": map[string]any{"bundle": map[string]any{
			"format_version": datapolicy.FormatVersionRego,
			"subjects":       subjects,
		}},
	})
	if err != nil {
		return nil, err
	}
	resource := map[string]any{
		"table": map[string]any{"catalogName": catalogName, "schemaName": draft.ProtectedSchema, "tableName": draft.ProtectedTable},
	}
	if column != "" {
		resource["column"] = map[string]any{
			"catalogName": catalogName, "schemaName": draft.ProtectedSchema, "tableName": draft.ProtectedTable, "columnName": column,
		}
	}
	input, err := json.Marshal(map[string]any{
		"context": map[string]any{"identity": map[string]any{"user": draft.TestUser}},
		"action":  map[string]any{"operation": "SelectFromColumns", "resource": resource},
	})
	if err != nil {
		return nil, err
	}
	eval, err := a.opaValidator.Eval(ctx, opavalidator.EvalRequest{
		Package: draft.Package, Policy: draft.Policy, Data: data, Input: input,
	})
	if err != nil {
		return nil, fmt.Errorf("eval: %w", err)
	}
	out := regoErrors(eval.Errors)
	if len(out) > 0 {
		return out, nil
	}
	if len(eval.RowFilters) == 0 && eval.ColumnMask == nil {
		out = append(out, datapolicy.RegoError{
			Message: fmt.Sprintf("the test user %s gets no row filter or column mask on %s.%s", draft.TestUser, draft.ProtectedSchema, draft.ProtectedTable),
		})
	}
	return out, nil
}
