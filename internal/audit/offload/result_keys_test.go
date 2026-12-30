package offload

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/store/model"
)

// TestQueryHistoryCarriesNoResultKeys: the cold copies of the query history are
// kept in the clear and far longer than results. A result is unreadable once
// its data key is deleted only if that key is in no such copy, so the archived
// field set is closed: a new field fails here until someone checked it.
func TestQueryHistoryCarriesNoResultKeys(t *testing.T) {
	t.Parallel()
	const why = "the query history is archived in the clear: never add a data key, sealed or not, " +
		"or anything from query_result_keys to it; if the new field is neither, add it here"

	docs := []struct {
		doc  any
		want string
	}{
		{executionDoc{}, "admitted_at agent_id bi_key_id duration_ms engine_id engine_query_id error_code fairness_key " +
			"finished_at id origin queue_class queue_reason queue_wait_ms queued_at request_id result_key rows_returned " +
			"saved_query_id sql started_at status target_binding_id target_catalog_id target_schema target_snapshot " +
			"trino_catalog user_id workspace_id"},
		{statementDoc{}, "duration_ms engine_query_id error_code error_message execution_id execution_started_at finished_at " +
			"id position query_handle result_bytes result_key result_sets rows_returned sql started_at status truncated"},
	}
	for _, d := range docs {
		doc, want := d.doc, d.want
		typ := reflect.TypeOf(doc)
		fields := map[string]bool{}
		for i := range typ.NumField() {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			fields[name] = true
		}
		if got := strings.Join(slices.Sorted(maps.Keys(fields)), " "); got != want {
			t.Errorf("%s archives the fields\n\t%s\nwant\n\t%s\n%s", typ.Name(), got, want, why)
		}
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "key_enc") {
			t.Errorf("%s: %s", typ.Name(), why)
		}
	}

	// Neither row the offload reads leads to the keys.
	secret := reflect.TypeFor[model.QueryResultKey]()
	for _, row := range []reflect.Type{reflect.TypeFor[model.QueryExecution](), reflect.TypeFor[model.QueryStatement]()} {
		for i := range row.NumField() {
			f := row.Field(i)
			typ := f.Type
			for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
				typ = typ.Elem()
			}
			if typ == secret || strings.Contains(f.Tag.Get("gorm"), "key_enc") {
				t.Errorf("%s.%s reaches query_result_keys: %s", row.Name(), f.Name, why)
			}
		}
	}
	store := reflect.TypeFor[QueryHistoryStore]()
	for i := range store.NumMethod() {
		m := store.Method(i).Type
		for j := range m.NumOut() {
			typ := m.Out(j)
			if typ.Kind() == reflect.Slice {
				typ = typ.Elem()
			}
			if typ == secret {
				t.Errorf("%s reads query_result_keys: %s", store.Method(i).Name, why)
			}
		}
	}
}
