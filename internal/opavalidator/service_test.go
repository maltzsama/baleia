package opavalidator

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

const goodPolicy = `package catalogs.lake

import rego.v1

rowFilters contains {"expression": "region = 'BR'"} if {
	input.action.resource.table.schemaName == "sales"
	input.action.resource.table.tableName == "orders"
}

columnMask := {"expression": "NULL"} if {
	column := input.action.resource.column
	"pii" in data.tags[column.catalogName][column.schemaName][column.tableName][column.columnName]
}

allow if {
	input.context.identity.user != "blocked"
}
`

const goodTests = `package catalogs.lake

import rego.v1

test_row_filter if {
	filters := rowFilters with input as {"action": {"resource": {"table": {"schemaName": "sales", "tableName": "orders"}}}}
	{"expression": "region = 'BR'"} in filters
}
`

func TestCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	resp, err := Check(ctx, CheckRequest{Package: "catalogs.lake", Policy: goodPolicy, Tests: goodTests}, time.Second)
	if err != nil || len(resp.Errors) != 0 {
		t.Fatalf("check = %+v, %v", resp, err)
	}
	if resp.Package != "catalogs.lake" {
		t.Fatalf("package = %q", resp.Package)
	}

	other, err := Check(ctx, CheckRequest{Package: "catalogs.other", Policy: goodPolicy}, time.Second)
	if err != nil || len(other.Errors) == 0 {
		t.Fatalf("wrong package = %+v, %v; want an error", other, err)
	}

	net, err := Check(ctx, CheckRequest{Package: "catalogs.lake", Policy: `package catalogs.lake

import rego.v1

allow if http.send({"method": "get", "url": "http://example.test"}).status_code == 200
`}, time.Second)
	if err != nil || len(net.Errors) == 0 {
		t.Fatalf("http.send = %+v, %v; want it refused", net, err)
	}

	batch, err := Check(ctx, CheckRequest{Package: "catalogs.lake", Policy: `package catalogs.lake

import rego.v1

batch contains i if some i, _ in input.action.filterResources
`}, time.Second)
	if err != nil || len(batch.Errors) == 0 {
		t.Fatalf("batch rule = %+v, %v; want it refused", batch, err)
	}

	syntax, err := Check(ctx, CheckRequest{Package: "catalogs.lake", Policy: "package catalogs.lake\nrowFilters := if {"}, time.Second)
	if err != nil || len(syntax.Errors) == 0 || syntax.Errors[0].Line == 0 {
		t.Fatalf("syntax = %+v, %v; want a positioned error", syntax, err)
	}

	// A reference that indexes data with a variable can read any document, so
	// it is refused even though the rendered text does not start with "data.".
	dynamic, err := Check(ctx, CheckRequest{Package: "catalogs.lake", Policy: `package catalogs.lake

import rego.v1

root := "baleia"
allow if data[root].bundle.format_version == 2
`}, time.Second)
	if err != nil || len(dynamic.Errors) == 0 {
		t.Fatalf("dynamic data reference = %+v, %v; want it refused", dynamic, err)
	}

	// A catalog named my-lake declares catalogs["my-lake"], which the check
	// accepts as the package the caller named.
	bracket, err := Check(ctx, CheckRequest{Package: `catalogs["my-lake"]`, Policy: "package catalogs[\"my-lake\"]\n\nimport rego.v1\n"}, time.Second)
	if err != nil || len(bracket.Errors) != 0 {
		t.Fatalf("bracket package = %+v, %v; want it accepted", bracket, err)
	}

	// time.now_ns is nondeterministic: a policy that depends on it would change
	// its answer between evaluations, so it is refused.
	nondet, err := Check(ctx, CheckRequest{Package: "catalogs.lake", Policy: `package catalogs.lake

import rego.v1

allow if time.now_ns() < 9999999999999999999
`}, time.Second)
	if err != nil || len(nondet.Errors) == 0 {
		t.Fatalf("time.now_ns = %+v, %v; want it refused", nondet, err)
	}

	// An aliased import of the whole data document reads every document, so it
	// is refused like any other out-of-allowlist data reference.
	alias, err := Check(ctx, CheckRequest{Package: "catalogs.lake", Policy: `package catalogs.lake

import rego.v1
import data as root

allow if root.baleia.bundle.format_version == 2
`}, time.Second)
	if err != nil || len(alias.Errors) == 0 {
		t.Fatalf("data alias import = %+v, %v; want it refused", alias, err)
	}
}

func TestTest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	resp, err := Test(ctx, TestRequest{Policy: goodPolicy, Tests: goodTests}, time.Second)
	if err != nil || len(resp.Errors) != 0 || len(resp.Results) != 1 || !resp.Results[0].Pass {
		t.Fatalf("test = %+v, %v", resp, err)
	}
	failing := goodTests + `
test_fails if {
	false
}
`
	resp, err = Test(ctx, TestRequest{Policy: goodPolicy, Tests: failing}, time.Second)
	if err != nil || len(resp.Results) != 2 {
		t.Fatalf("failing test = %+v, %v", resp, err)
	}
	found := false
	for _, r := range resp.Results {
		if r.Name == "test_fails" && !r.Pass {
			found = true
		}
	}
	if !found {
		t.Fatalf("failing test not reported: %+v", resp.Results)
	}
}

func TestEval(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	data := json.RawMessage(`{"tags":{"lake":{"sales":{"orders":{"email":["pii"]}}}}}`)
	input := json.RawMessage(`{"context":{"identity":{"user":"u_ana"}},"action":{"resource":{"table":{"catalogName":"lake","schemaName":"sales","tableName":"orders"},"column":{"catalogName":"lake","schemaName":"sales","tableName":"orders","columnName":"email"}}}}`)
	resp, err := Eval(ctx, EvalRequest{Package: "catalogs.lake", Policy: goodPolicy, Data: data, Input: input}, time.Second)
	if err != nil || len(resp.Errors) != 0 {
		t.Fatalf("eval = %+v, %v", resp, err)
	}
	if resp.Allow == nil || !*resp.Allow || len(resp.RowFilters) != 1 || resp.RowFilters[0].Expression != "region = 'BR'" {
		t.Fatalf("eval = %+v", resp)
	}
	if resp.ColumnMask == nil || resp.ColumnMask.Expression != "NULL" {
		t.Fatalf("column mask = %+v", resp.ColumnMask)
	}

	wrong, err := Eval(ctx, EvalRequest{Package: "catalogs.lake", Policy: `package catalogs.lake

import rego.v1

rowFilters := "oops"
`}, time.Second)
	if err != nil || len(wrong.Errors) == 0 {
		t.Fatalf("wrong shape = %+v, %v; want an error", wrong, err)
	}
}
