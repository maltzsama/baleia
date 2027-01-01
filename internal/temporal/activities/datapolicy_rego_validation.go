package activities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/opaclient"
)

// dataPolicyRegoStore is the part of the data policy store Rego validation
// reads and writes; *repo.DataPolicies implements it.
type dataPolicyRegoStore interface {
	GetRego(ctx context.Context, catalogID uuid.UUID) (datapolicy.RegoDraft, error)
	RecordRegoValidation(ctx context.Context, catalogID uuid.UUID, version int64, validation datapolicy.Validation, errs []datapolicy.RegoError, allow bool, generation string) error
	ListSubjectSources(ctx context.Context) ([]datapolicy.SubjectSource, error)
	// ColumnTagsForTable returns a table's column tags by column name, from
	// its stored properties (ADR 0033); a value Baleia cannot read is left out.
	ColumnTagsForTable(ctx context.Context, tableID db.UUID) (map[string][]string, error)
}

// SetDataPolicyRegoStore wires the store whose Rego drafts are validated.
func (a *Activities) SetDataPolicyRegoStore(s dataPolicyRegoStore) { a.regoStore = s }

// SetOPAValidator wires the OPA validator service client (ADR 0034).
func (a *Activities) SetOPAValidator(c *opaclient.Client) { a.opaValidator = c }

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

	check, err := a.opaValidator.Check(ctx, opaclient.CheckRequest{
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
		tests, err := a.opaValidator.Test(ctx, opaclient.TestRequest{Policy: draft.Policy, Tests: draft.Tests})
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
	return a.regoStore.RecordRegoValidation(ctx, catalogID, draft.Version, validation, errs, check.HasAllow, draft.Generation)
}

func regoErrors(in []opaclient.Error) []datapolicy.RegoError {
	out := make([]datapolicy.RegoError, 0, len(in))
	for _, e := range in {
		out = append(out, datapolicy.RegoError{File: e.File, Line: e.Line, Column: e.Column, Message: e.Message})
	}
	return out
}

// checkRegoAccess runs Baleia's ADR 0033 check on the catalog's Rego the way
// Trino asks it: one GetRowFilters request and one GetColumnMask per column of
// the protected table, with the test user in the subject map. A wrong-shape
// answer closes.
func (a *Activities) checkRegoAccess(ctx context.Context, draft datapolicy.RegoDraft) ([]datapolicy.RegoError, error) {
	if draft.TestUser == "" || draft.ProtectedSchema == "" || draft.ProtectedTable == "" {
		return []datapolicy.RegoError{{Message: "test_user, protected_schema and protected_table are required to check the Rego"}}, nil
	}
	cat, err := a.store.GetCatalogByID(ctx, db.UUID{Bytes: draft.CatalogID, Valid: true})
	if err != nil {
		return nil, fmt.Errorf("read the catalog: %w", err)
	}
	catalogName := string(cat.Name)
	if bindings, err := a.store.ListBindingsByCatalog(ctx, cat.ID); err == nil {
		for _, b := range bindings {
			eng, err := a.store.GetEngineByID(ctx, b.EngineID)
			if err != nil || !datapolicy.Enforced(eng) {
				continue
			}
			catalogName = b.EngineCatalogName
			break
		}
	}
	tableID, err := a.store.GetMetadataTableByName(ctx, db.GetMetadataTableByNameParams{
		CatalogID: cat.ID, Namespace: []string{draft.ProtectedSchema}, Name: draft.ProtectedTable,
	})
	if err != nil {
		return []datapolicy.RegoError{{Message: fmt.Sprintf("the protected table %s.%s has no metadata: run a metadata sync", draft.ProtectedSchema, draft.ProtectedTable)}}, nil
	}
	cols, err := a.store.ListMetadataColumns(ctx, tableID)
	if err != nil || len(cols) == 0 {
		return []datapolicy.RegoError{{Message: fmt.Sprintf("the protected table %s.%s has no columns in its metadata", draft.ProtectedSchema, draft.ProtectedTable)}}, nil
	}
	var sources []datapolicy.SubjectSource
	sources, err = a.regoStore.ListSubjectSources(ctx)
	if err != nil {
		return nil, fmt.Errorf("build the subject map: %w", err)
	}
	mode := "uuid"
	if a.cfg != nil && a.cfg.TrinoUserIdentity != "" {
		mode = a.cfg.TrinoUserIdentity
	}
	subjects := datapolicy.Subjects(mode, sources)
	if _, ok := subjects[draft.TestUser]; !ok {
		return []datapolicy.RegoError{{Message: fmt.Sprintf("the test user %s is not in the subject map", draft.TestUser)}}, nil
	}
	columnTags, err := a.regoStore.ColumnTagsForTable(ctx, tableID)
	if err != nil {
		return nil, fmt.Errorf("read the column tags: %w", err)
	}
	// Trino resolves names in lowercase, so the check asks with lowercase names,
	// matching the data.tags keys ColumnTagsForTable builds.
	schema, table := strings.ToLower(draft.ProtectedSchema), strings.ToLower(draft.ProtectedTable)
	data, err := json.Marshal(map[string]any{
		"tags": tagData(catalogName, schema, table, columnTags),
		"baleia": map[string]any{"bundle": map[string]any{
			"format_version": datapolicy.FormatVersionRego,
			"subjects":       subjects,
		}},
	})
	if err != nil {
		return nil, err
	}
	tableRes := map[string]any{"catalogName": catalogName, "schemaName": schema, "tableName": table}
	eval := func(operation string, resource map[string]any) (opaclient.EvalResponse, error) {
		input, err := json.Marshal(map[string]any{
			"context": map[string]any{"identity": map[string]any{"user": draft.TestUser}},
			"action":  map[string]any{"operation": operation, "resource": resource},
		})
		if err != nil {
			return opaclient.EvalResponse{}, err
		}
		return a.opaValidator.Eval(ctx, opaclient.EvalRequest{
			Package: draft.Package, Policy: draft.Policy, Data: data, Input: input,
		})
	}
	// The row filter and every column's mask are all evaluated, so a wrong-shape
	// answer on a later column still fails the draft even after an earlier
	// column produced a valid mask.
	filters, err := eval("GetRowFilters", map[string]any{"table": tableRes})
	if err != nil {
		return nil, fmt.Errorf("eval row filters: %w", err)
	}
	var errs []datapolicy.RegoError
	errs = append(errs, regoErrors(filters.Errors)...)
	restricted := len(filters.RowFilters) > 0
	for _, col := range cols {
		column := map[string]any{
			"catalogName": catalogName, "schemaName": schema, "tableName": table, "columnName": strings.ToLower(col.Name),
		}
		mask, err := eval("GetColumnMask", map[string]any{"column": column})
		if err != nil {
			return nil, fmt.Errorf("eval column mask: %w", err)
		}
		errs = append(errs, regoErrors(mask.Errors)...)
		if mask.ColumnMask != nil {
			restricted = true
		}
	}
	if len(errs) > 0 {
		return errs, nil
	}
	if restricted {
		return nil, nil
	}
	return []datapolicy.RegoError{{
		Message: fmt.Sprintf("the test user %s gets no row filter or column mask on %s.%s", draft.TestUser, draft.ProtectedSchema, draft.ProtectedTable),
	}}, nil
}

// tagData renders a table's column tags as the data.tags the hosted Rego reads
// (ADR 0033): catalog → schema → table → column name → tags, with the schema
// and table lowercase as Trino resolves them.
func tagData(catalog, schema, table string, tags map[string][]string) map[string]any {
	columns := make(map[string]any, len(tags))
	for name, list := range tags {
		columns[name] = list
	}
	return map[string]any{catalog: map[string]any{strings.ToLower(schema): map[string]any{strings.ToLower(table): columns}}}
}
