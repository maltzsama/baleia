package metadata

import (
	"context"
	"fmt"
	"strings"

	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryengine"
)

// FunctionReference is one function of an engine's catalog (#788). Signature,
// Description and Kind are empty when the engine does not expose them; nothing
// is invented to fill them.
type FunctionReference struct {
	Name        string
	Signature   string
	Description string
	Kind        string
}

// Functions reads the engine's function catalog in a read-only session opened
// from spec, via the dialect's FunctionQuery, and adds the dialect's table
// functions. Rows are name, then optional signature, description and kind
// columns, unless the dialect's rows are typed. An engine without a function
// query yields nil.
func Functions(ctx context.Context, eng queryengine.Engine, spec queryengine.SessionSpec) ([]FunctionReference, error) {
	query := eng.Dialect().FunctionQuery()
	if query == "" {
		return nil, nil
	}
	spec.ReadOnly = true
	spec.Tags.Source = "functions"
	sess, err := eng.OpenSession(ctx, spec)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sess.Close() }()

	var out []FunctionReference
	// SHOW FUNCTIONS returns Name, Return Type, Argument Types, Function Type,
	// Deterministic — not the generic name/signature/description/kind.
	typed := eng.Dialect().FunctionRowsTyped()
	err = sess.Execute(ctx, query, queryengine.Callbacks{}, &rowSink{row: func(r []nullString) error {
		if len(r) == 0 || r[0].null || strings.TrimSpace(r[0].s) == "" {
			return nil
		}
		ref := FunctionReference{Name: r[0].s}
		if typed {
			if len(r) > 2 && !r[2].null && r[2].s != "" {
				args := r[2].s
				if len(r) > 1 && !r[1].null && r[1].s != "" {
					ref.Signature = r[0].s + "(" + args + ") → " + r[1].s
				} else {
					ref.Signature = r[0].s + "(" + args + ")"
				}
			}
			if len(r) > 3 && !r[3].null {
				ref.Kind = r[3].s
			}
			out = append(out, ref)
			return nil
		}
		if len(r) > 1 && !r[1].null {
			ref.Signature = r[1].s
		}
		if len(r) > 2 && !r[2].null {
			ref.Description = r[2].s
		}
		if len(r) > 3 && !r[3].null {
			ref.Kind = r[3].s
		}
		out = append(out, ref)
		return nil
	}})
	if err != nil {
		return nil, fmt.Errorf("list functions: %w", err)
	}
	// The engine can report the same function once per catalog or schema where
	// it is registered (Trino's SHOW FUNCTIONS does); the reference is per
	// signature, so identical rows collapse.
	return withTableFunctions(dedupeFunctions(out), eng.Dialect().TableFunctions()), nil
}

// withTableFunctions adds the table functions the engine did not list as such.
// A scalar function of the same name (range) is another function.
func withTableFunctions(refs []FunctionReference, extra []dialect.TableFunction) []FunctionReference {
	listed := make(map[string]bool)
	for _, ref := range refs {
		if ref.Kind == "table" {
			listed[strings.ToLower(ref.Name)] = true
		}
	}
	for _, f := range extra {
		if !listed[f.Name] {
			refs = append(refs, FunctionReference{Name: f.Name, Signature: f.Signature, Kind: "table"})
		}
	}
	return refs
}

// dedupeFunctions drops exact duplicates while preserving first-seen order.
func dedupeFunctions(refs []FunctionReference) []FunctionReference {
	if len(refs) < 2 {
		return refs
	}
	seen := make(map[FunctionReference]struct{}, len(refs))
	kept := refs[:0]
	for _, ref := range refs {
		if _, ok := seen[ref]; ok {
			continue
		}
		seen[ref] = struct{}{}
		kept = append(kept, ref)
	}
	return kept
}
