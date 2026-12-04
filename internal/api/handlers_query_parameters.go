package api

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/queryparams"
)

// bindRunParameters replaces the ":name" parameters of the SQL of a run with the
// typed literals of the values sent (#1216), in the dialect of the target's
// engine. SQL without parameters comes back as it was. A problem with a value is
// answered as field errors keyed "parameters.<name>"; the second result is then
// the 422 to send.
func (h *QueryHandlers) bindRunParameters(engineKind, sql string, values *[]QueryParameterValue) (string, *UnprocessableEntityJSONResponse, error) {
	d, ok := h.dialects.ForEngineKind(engineKind)
	if !ok {
		d, ok = h.dialects.ForEngineKind(dialect.Trino)
	}
	if !ok {
		return sql, nil, nil
	}
	var params []queryparams.Param
	if values != nil {
		if len(*values) > queryparams.MaxParameters {
			out := unprocessableFields("too many query parameters", FieldError{Field: "parameters", Code: FieldCodeTooLong})
			return "", &out, nil
		}
		var bad []FieldError
		for _, v := range *values {
			if !queryparams.ValidName(v.Name) {
				bad = append(bad, FieldError{Field: "parameters." + v.Name, Code: FieldCodeInvalidFormat})
				continue
			}
			params = append(params, queryparams.Param{Name: v.Name, Type: queryparams.Type(v.Type), Value: v.Value})
		}
		if len(bad) > 0 {
			out := unprocessableFields("invalid query parameters", bad...)
			return "", &out, nil
		}
	}
	bound, err := queryparams.Bind(d, sql, params)
	var problems *queryparams.Error
	switch {
	case err == nil:
		return bound, nil, nil
	case errors.As(err, &problems):
		fields := make([]FieldError, len(problems.Problems))
		for i, p := range problems.Problems {
			fields[i] = FieldError{Field: "parameters." + p.Name, Code: FieldCode(p.Code)}
		}
		out := unprocessableFields("invalid query parameters", fields...)
		return "", &out, nil
	case errors.Is(err, queryparams.ErrTooMany):
		out := unprocessableFields("too many query parameters", FieldError{Field: "parameters", Code: FieldCodeTooLong})
		return "", &out, nil
	case errors.Is(err, dialect.ErrInvalid):
		// SQL the tokenizer cannot read: the run reports it as it always did.
		return sql, nil, nil
	}
	return "", nil, err
}

// parameterDefinitions are the definitions kept with a saved query (#1216),
// checked by queryparams. Nil in means the request did not send any.
func parameterDefinitions(in *[]QueryParameter) ([]queryparams.Definition, []FieldError) {
	if in == nil {
		return nil, nil
	}
	defs := make([]queryparams.Definition, len(*in))
	for i, p := range *in {
		defs[i] = queryparams.Definition{Name: p.Name, Type: queryparams.Type(p.Type), Default: p.Default}
		if p.Sensitive != nil {
			defs[i].Sensitive = *p.Sensitive
		}
	}
	var bad []FieldError
	for _, problem := range queryparams.CheckDefinitions(defs) {
		field := "parameters"
		if problem.Field != "" {
			field = "parameters." + problem.Field
		}
		bad = append(bad, FieldError{Field: field, Code: FieldCode(problem.Code)})
	}
	return defs, bad
}

// parametersJSON is the stored form of the definitions: always an array.
func parametersJSON(defs []queryparams.Definition) []byte {
	if len(defs) == 0 {
		return []byte("[]")
	}
	raw, err := json.Marshal(defs)
	if err != nil {
		return []byte("[]")
	}
	return raw
}

// publicParameters reads stored definitions for a response; unreadable ones are
// none. It is never nil, so a response always carries the array.
func publicParameters(raw []byte) []QueryParameter {
	out := []QueryParameter{}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return out
	}
	var defs []queryparams.Definition
	if err := json.Unmarshal(raw, &defs); err != nil {
		return out
	}
	for _, d := range defs {
		p := QueryParameter{Name: d.Name, Type: QueryParameterType(d.Type), Default: d.Default}
		if d.Sensitive {
			sensitive := true
			p.Sensitive = &sensitive
		}
		out = append(out, p)
	}
	return out
}
