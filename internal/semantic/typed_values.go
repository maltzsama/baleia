package semantic

import (
	"encoding/json"
	"regexp"
	"strconv"
	"time"

	"github.com/maltzsama/baleia/internal/dialect"
)

// typedValue is a filter value that renders as a literal of one logical type
// instead of by its JSON shape: "2026-01-31" on a date dimension is a DATE
// literal, and a 64-bit integer the browser sent as text stays exact.
type typedValue struct {
	t dialect.LogicalType
	v any
}

var (
	intTextRe      = regexp.MustCompile(`^-?[0-9]{1,19}$`)
	dateTextRe     = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	wallTimeLayout = []string{"2006-01-02T15:04:05.999999", "2006-01-02 15:04:05.999999", "2006-01-02T15:04", "2006-01-02 15:04"}
)

// WithTypedFilterValues returns q with the filter values of dimensions typed
// as the dimension is, where the value says so unambiguously. A value that does
// not fit its dimension is left exactly as it was sent, so a query that
// compiled before compiles the same way now.
//
//   - int64: an integer written as text (a JavaScript number cannot hold 64 bits)
//   - date: YYYY-MM-DD
//   - timestamp: a wall-clock time without an offset
//   - timestamptz: an RFC 3339 time with Z or an offset
func (q ExploreQuery) WithTypedFilterValues(models map[string]Model) ExploreQuery {
	base, ok := models[q.Model]
	if !ok || len(q.Filters) == 0 {
		return q
	}
	fields, err := q.resolveFields(models, base)
	if err != nil {
		return q
	}
	out := q
	out.Filters = make([]ExploreFilter, len(q.Filters))
	for i, f := range q.Filters {
		out.Filters[i] = f
		field := fields[f.Field]
		if field == nil || field.dimension == nil || len(f.Values) == 0 {
			continue
		}
		values := make([]any, len(f.Values))
		for j, v := range f.Values {
			values[j] = typedFilterValue(field.dimension.Type, v)
		}
		out.Filters[i].Values = values
	}
	return out
}

func typedFilterValue(t dialect.LogicalType, v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	switch t {
	case dialect.TypeInt64:
		if intTextRe.MatchString(s) {
			if _, err := strconv.ParseInt(s, 10, 64); err == nil {
				return json.Number(s)
			}
		}
	case dialect.TypeDate:
		if dateTextRe.MatchString(s) {
			if _, err := time.Parse(time.DateOnly, s); err == nil {
				return typedValue{t: dialect.TypeDate, v: s}
			}
		}
	case dialect.TypeTimestamp:
		for _, layout := range wallTimeLayout {
			if ts, err := time.Parse(layout, s); err == nil {
				return typedValue{t: dialect.TypeTimestamp, v: ts}
			}
		}
	case dialect.TypeTimestampTZ:
		if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return typedValue{t: dialect.TypeTimestampTZ, v: ts}
		}
	}
	return v
}
