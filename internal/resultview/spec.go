// Package resultview sorts, filters and searches a stored result (#1203). The
// whole stored Arrow object is read, never the pages a client happened to load,
// and the answer is the list of rows in the order the view shows them, which
// arrowipc.TakeRows turns into pages or an export.
package resultview

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Operators of a filter.
const (
	OpEq         = "eq"
	OpNe         = "ne"
	OpLt         = "lt"
	OpLte        = "lte"
	OpGt         = "gt"
	OpGte        = "gte"
	OpContains   = "contains"
	OpStartsWith = "starts_with"
	OpEndsWith   = "ends_with"
	OpIsNull     = "is_null"
	OpNotNull    = "not_null"
)

// Bounds on what a request may ask for, so a view stays cheap to describe.
const (
	maxSortKeys    = 8
	maxFilters     = 16
	maxValueLength = 1024
	maxNumberChars = 64
	maxSearchCols  = 1024
)

// Spec is a view of a stored result: the rows that pass every filter and
// contain the searched text, in the order of the sort keys, then in stored
// order. NULL sorts last in either direction.
type Spec struct {
	Sort    []SortKey `json:"sort,omitempty"`
	Filters []Filter  `json:"filters,omitempty"`
	Search  *Search   `json:"search,omitempty"`
}

// SortKey orders by one column.
type SortKey struct {
	Column string `json:"column"`
	Desc   bool   `json:"desc,omitempty"`
}

// Filter keeps the rows whose column passes the operator. A comparison with a
// NULL is never true, as in SQL; is_null and not_null test for it.
type Filter struct {
	Column string `json:"column"`
	Op     string `json:"op"`
	Value  string `json:"value,omitempty"`
}

// Search keeps the rows with the text, ignoring case, in the value of any of
// the columns (all of them when none is named), as they are exported.
type Search struct {
	Query   string   `json:"query"`
	Columns []string `json:"columns,omitempty"`
}

// SpecError is a request the caller can fix; its message is for them.
type SpecError struct{ Message string }

func (e *SpecError) Error() string { return e.Message }

func specErrorf(format string, args ...any) *SpecError {
	return &SpecError{Message: fmt.Sprintf(format, args...)}
}

// Parse reads a view from its JSON form and checks what does not depend on the
// result's columns. An empty string is the view that changes nothing.
func Parse(raw string) (Spec, error) {
	var spec Spec
	if raw == "" {
		return spec, nil
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&spec); err != nil {
		return Spec{}, specErrorf("the view is not valid: %v", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Spec{}, specErrorf("the view is not valid: unexpected data after it")
	}
	if len(spec.Sort) > maxSortKeys {
		return Spec{}, specErrorf("a view sorts by at most %d columns", maxSortKeys)
	}
	if len(spec.Filters) > maxFilters {
		return Spec{}, specErrorf("a view has at most %d filters", maxFilters)
	}
	for _, key := range spec.Sort {
		if key.Column == "" {
			return Spec{}, specErrorf("a sort key needs a column")
		}
	}
	for _, filter := range spec.Filters {
		if filter.Column == "" {
			return Spec{}, specErrorf("a filter needs a column")
		}
		if len(filter.Value) > maxValueLength {
			return Spec{}, specErrorf("a filter value is at most %d characters", maxValueLength)
		}
		switch filter.Op {
		case OpEq, OpNe, OpLt, OpLte, OpGt, OpGte, OpContains, OpStartsWith, OpEndsWith, OpIsNull, OpNotNull:
		default:
			return Spec{}, specErrorf("unknown filter operator %q", filter.Op)
		}
	}
	if spec.Search != nil {
		if len(spec.Search.Query) > maxValueLength {
			return Spec{}, specErrorf("the search text is at most %d characters", maxValueLength)
		}
		if len(spec.Search.Columns) > maxSearchCols {
			return Spec{}, specErrorf("a search covers at most %d columns", maxSearchCols)
		}
		if spec.Search.Query == "" {
			spec.Search = nil
		}
	}
	return spec, nil
}

// Empty reports a view that shows the result as stored.
func (s Spec) Empty() bool {
	return len(s.Sort) == 0 && len(s.Filters) == 0 && s.Search == nil
}

// Key is the view in one canonical form, for caching.
func (s Spec) Key() string {
	encoded, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	return string(encoded)
}
