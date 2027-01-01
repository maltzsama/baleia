// Package opavalidator is the OPA service Baleia orchestrates (ADR 0034): it
// wraps the OPA Go library, never the CLI, and exposes check, test and eval over
// HTTP. It is deployed as its own service; no Baleia API or worker process links
// OPA.
package opavalidator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/maltzsama/baleia/internal/opaclient"
	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/open-policy-agent/opa/v1/rego"
	"github.com/open-policy-agent/opa/v1/storage/inmem"
	"github.com/open-policy-agent/opa/v1/tester"
)

// DefaultTimeout bounds one check, test run or eval. The HTTP server also
// enforces it per request.
const DefaultTimeout = 10 * time.Second

// The service speaks the client's types; this package is the only one that
// links OPA.
type (
	Error         = opaclient.Error
	CheckRequest  = opaclient.CheckRequest
	CheckResponse = opaclient.CheckResponse
	TestRequest   = opaclient.TestRequest
	TestResult    = opaclient.TestResult
	TestResponse  = opaclient.TestResponse
	EvalRequest   = opaclient.EvalRequest
	RowFilter     = opaclient.RowFilter
	ColumnMask    = opaclient.ColumnMask
	EvalResponse  = opaclient.EvalResponse
)

// Capabilities is OPA's own capabilities minus the network, environment and
// nondeterministic functions: validation must not reach the network or the
// server's environment, and a policy must not depend on values that change
// between evaluations (time, random, uuids), which would make its published
// answer and its stored-result effect unstable.
func Capabilities() *ast.Capabilities {
	caps := ast.CapabilitiesForThisVersion()
	builtins := make([]*ast.Builtin, 0, len(caps.Builtins))
	for _, b := range caps.Builtins {
		switch {
		case b.Name == "http.send", b.Name == "opa.runtime", strings.HasPrefix(b.Name, "net."), b.Nondeterministic:
			continue
		}
		builtins = append(builtins, b)
	}
	caps.Builtins = builtins
	caps.AllowNet = []string{}
	return caps
}

func parserOptions(caps *ast.Capabilities) ast.ParserOptions {
	return ast.ParserOptions{RegoVersion: ast.RegoV1, Capabilities: caps, ProcessAnnotation: true}
}

// modules parses the policy and, when present, its tests. Parse errors come
// back as Error values.
func modules(policy, tests string, caps *ast.Capabilities) (map[string]*ast.Module, []Error) {
	var errs []Error
	out := make(map[string]*ast.Module, 2)
	parse := func(file, text string) {
		if text == "" {
			return
		}
		m, err := ast.ParseModuleWithOpts(file, text, parserOptions(caps))
		if err != nil {
			var astErrs ast.Errors
			if errors.As(err, &astErrs) {
				for _, e := range astErrs {
					errs = append(errs, fromAST(e))
				}
			} else {
				errs = append(errs, Error{File: file, Message: err.Error()})
			}
			return
		}
		out[file] = m
	}
	if strings.TrimSpace(policy) == "" {
		errs = append(errs, Error{File: "policy.rego", Message: "the policy is empty"})
	} else {
		parse("policy.rego", policy)
	}
	parse("policy_test.rego", tests)
	slices.SortFunc(errs, compareError)
	return out, errs
}

func fromAST(e *ast.Error) Error {
	out := Error{Code: e.Code, Message: e.Message}
	if e.Location != nil {
		out.File, out.Line, out.Column = e.Location.File, e.Location.Row, e.Location.Col
	}
	return out
}

func compareError(a, b Error) int {
	if c := strings.Compare(a.File, b.File); c != 0 {
		return c
	}
	if a.Line != b.Line {
		return a.Line - b.Line
	}
	if a.Column != b.Column {
		return a.Column - b.Column
	}
	return strings.Compare(a.Message, b.Message)
}

func compile(parsed map[string]*ast.Module, caps *ast.Capabilities, strict bool) (*ast.Compiler, []Error) {
	compiler := ast.NewCompiler().
		WithCapabilities(caps).
		WithStrict(strict).
		WithEnablePrintStatements(false)
	compiler.Compile(parsed)
	if !compiler.Failed() {
		return compiler, nil
	}
	errs := make([]Error, 0, len(compiler.Errors))
	for _, e := range compiler.Errors {
		errs = append(errs, fromAST(e))
	}
	slices.SortFunc(errs, compareError)
	return nil, errs
}

// packagePath returns the package path of a module, e.g. "catalogs.lake".
func packagePath(m *ast.Module) string {
	return strings.TrimPrefix(m.Package.Path.String(), "data.")
}

// packageIdentity canonically names a package path, quoting segments that need
// it, so "catalogs.my-lake" and `catalogs["my-lake"]` compare by their parts.
func packageIdentity(m *ast.Module, caps *ast.Capabilities) string {
	return m.Package.Path.String()
}

// expectedPackage is the canonical package path of a declared package string.
func expectedPackage(expected string, caps *ast.Capabilities) (string, bool) {
	if expected == "" {
		return "", true
	}
	m, err := ast.ParseModuleWithOpts("expected.rego", "package "+expected+"\n", parserOptions(caps))
	if err != nil {
		return "", false
	}
	return packageIdentity(m, caps), true
}

// forbiddenRules lists the rules a catalog's Rego may not define (ADR 0034):
// Trino's batch endpoints are answered by Baleia from columnMask, so a rule
// named batch or batchColumnMasks would never be read.
var forbiddenRules = []string{"batch", "batchColumnMasks"}

// hasAllowRule reports whether the policy defines an allow rule: an undefined
// allow then denies (ADR 0034 allows it to only deny).
func hasAllowRule(m *ast.Module) bool {
	if m == nil {
		return false
	}
	for _, rule := range m.Rules {
		if rule.Head != nil && string(rule.Head.Name) == "allow" {
			return true
		}
	}
	return false
}

// forbiddenRefs refuses references to data outside the file's own package,
// data.tags and the bundle's subjects: a policy cannot reach Baleia's adapter
// (a recursion stops the whole bundle) or another catalog's Rego.
func forbiddenRefs(m *ast.Module, own string) []Error {
	if m == nil {
		return nil
	}
	ownPrefix := "data." + own
	allowed := func(ref string) bool {
		return ref == ownPrefix || strings.HasPrefix(ref, ownPrefix+".") || strings.HasPrefix(ref, ownPrefix+"[") ||
			ref == "data.tags" || strings.HasPrefix(ref, "data.tags.") || strings.HasPrefix(ref, "data.tags[") ||
			ref == "data.baleia.bundle.subjects" || strings.HasPrefix(ref, "data.baleia.bundle.subjects.") ||
			strings.HasPrefix(ref, "data.baleia.bundle.subjects[")
	}
	var errs []Error
	for _, imp := range m.Imports {
		path := strings.Trim(imp.Path.String(), `"`)
		// The bare data document aliased (import data as root) reads every
		// document, so it is refused exactly like an out-of-allowlist path.
		if (path == "data" || strings.HasPrefix(path, "data.")) && !allowed(path) {
			errs = append(errs, Error{File: "policy.rego", Message: fmt.Sprintf("the policy may only read %s, data.tags and the bundle subjects, not %s", ownPrefix, path)})
		}
	}
	ast.WalkRefs(m, func(ref ast.Ref) bool {
		if len(ref) == 0 {
			return false
		}
		if v, ok := ref[0].Value.(ast.Var); !ok || string(v) != "data" {
			return false
		}
		if len(ref) == 1 {
			return false // the bare data document is not a reference to read
		}
		// A reference whose first key under data is not a string literal is a
		// dynamic read (data[root].…): it can reach any document, so it is
		// refused outright rather than matched against the allowlist.
		if _, ok := ref[1].Value.(ast.String); !ok {
			errs = append(errs, Error{File: "policy.rego", Message: "the policy may not index data with a variable"})
			return false
		}
		name := ref.String()
		if !allowed(name) {
			errs = append(errs, Error{File: "policy.rego", Message: fmt.Sprintf("the policy may only read %s, data.tags and the bundle subjects, not %s", ownPrefix, name)})
		}
		return false
	})
	slices.SortFunc(errs, compareError)
	return slices.CompactFunc(errs, func(a, b Error) bool { return a.Message == b.Message })
}

func packageErrors(expected, pkg string, m *ast.Module, caps *ast.Capabilities) []Error {
	var errs []Error
	wantPath, ok := expectedPackage(expected, caps)
	if expected != "" && (!ok || m == nil || packageIdentity(m, caps) != wantPath) {
		errs = append(errs, Error{
			File:    "policy.rego",
			Message: fmt.Sprintf("the policy must be in package %s, not %s", expected, pkg),
		})
	}
	for _, name := range forbiddenRules {
		if m != nil && m.Rules != nil {
			for _, rule := range m.Rules {
				if rule.Head != nil && string(rule.Head.Name) == name {
					errs = append(errs, Error{
						File:    "policy.rego",
						Line:    rule.Location.Row,
						Column:  rule.Location.Col,
						Message: fmt.Sprintf("the rule %s is answered by Baleia from columnMask and must not be defined", name),
					})
				}
			}
		}
	}
	if m != nil {
		errs = append(errs, forbiddenRefs(m, pkg)...)
	}
	return errs
}

// Check runs the strict compile over the policy and its tests, with OPA's
// capabilities file minus the network and environment functions.
func Check(ctx context.Context, req CheckRequest, timeout time.Duration) (CheckResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	caps := Capabilities()
	resp := CheckResponse{Package: req.Package, Errors: []Error{}}
	parsed, errs := modules(req.Policy, req.Tests, caps)
	if m := parsed["policy.rego"]; m != nil {
		resp.Package = packagePath(m)
		errs = append(errs, packageErrors(req.Package, packagePath(m), m, caps)...)
		resp.HasAllow = hasAllowRule(m)
	}
	if len(errs) > 0 {
		slices.SortFunc(errs, compareError)
		resp.Errors = errs
		return resp, nil
	}
	if _, errs := compile(parsed, caps, true); len(errs) > 0 {
		resp.Errors = errs
		return resp, nil
	}
	select {
	case <-ctx.Done():
		return CheckResponse{}, ctx.Err()
	default:
	}
	return resp, nil
}

// Test runs the tests written next to the policy with OPA's tester, the same
// engine the opa test CLI uses.
func Test(ctx context.Context, req TestRequest, timeout time.Duration) (TestResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	caps := Capabilities()
	resp := TestResponse{Results: []TestResult{}, Errors: []Error{}}
	parsed, errs := modules(req.Policy, req.Tests, caps)
	if len(errs) > 0 {
		resp.Errors = errs
		return resp, nil
	}
	compiler, errs := compile(parsed, caps, false)
	if len(errs) > 0 {
		resp.Errors = errs
		return resp, nil
	}
	runner := tester.NewRunner().
		SetCompiler(compiler).
		SetStore(inmem.New()).
		SetTimeout(timeout)
	ch, err := runner.SetModules(parsed).RunTests(ctx, nil)
	if err != nil {
		resp.Errors = []Error{{Message: err.Error()}}
		return resp, nil
	}
	for result := range ch {
		if result == nil {
			continue
		}
		item := TestResult{
			Package: result.Package, Name: result.Name, Pass: result.Pass(), Skipped: result.Skip,
		}
		if result.Location != nil {
			item.File, item.Line, item.Column = result.Location.File, result.Location.Row, result.Location.Col
		}
		if result.Error != nil {
			item.Error = result.Error.Error()
		}
		resp.Results = append(resp.Results, item)
	}
	slices.SortFunc(resp.Results, func(a, b TestResult) int {
		if c := strings.Compare(a.Package, b.Package); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return resp, nil
}

// Eval evaluates the catalog's Rego for one input with the data it can read
// and returns Trino's contract answers. A value of the wrong shape is an error,
// never passed through (ADR 0034: an answer of the wrong shape closes).
func Eval(ctx context.Context, req EvalRequest, timeout time.Duration) (EvalResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	caps := Capabilities()
	resp := EvalResponse{RowFilters: []RowFilter{}, Errors: []Error{}}
	parsed, errs := modules(req.Policy, "", caps)
	if len(errs) > 0 {
		resp.Errors = errs
		return resp, nil
	}
	m := parsed["policy.rego"]
	if m == nil {
		resp.Errors = []Error{{File: "policy.rego", Message: "the policy is empty"}}
		return resp, nil
	}
	pkg := packagePath(m)
	if errs := packageErrors(req.Package, pkg, m, caps); len(errs) > 0 {
		resp.Errors = errs
		return resp, nil
	}
	if errs := packageErrors("", pkg, m, caps); len(errs) > 0 {
		resp.Errors = errs
		return resp, nil
	}
	if _, errs := compile(parsed, caps, false); len(errs) > 0 {
		resp.Errors = errs
		return resp, nil
	}
	data := map[string]any{}
	if len(req.Data) > 0 {
		if err := json.Unmarshal(req.Data, &data); err != nil {
			return EvalResponse{}, fmt.Errorf("decode data: %w", err)
		}
	}
	var input any
	if len(req.Input) > 0 {
		if err := json.Unmarshal(req.Input, &input); err != nil {
			return EvalResponse{}, fmt.Errorf("decode input: %w", err)
		}
	}
	dataRef := strings.TrimPrefix(m.Package.Path.String(), "data.")
	query := func(expr string) (value any, defined bool, err error) {
		rs, err := rego.New(
			rego.Query(expr),
			rego.Module("policy.rego", req.Policy),
			rego.Store(inmem.NewFromObject(data)),
			rego.Input(input),
			rego.Capabilities(caps),
			rego.SetRegoVersion(ast.RegoV1),
		).Eval(ctx)
		if err != nil {
			return nil, false, err
		}
		if len(rs) == 0 || len(rs[0].Expressions) == 0 {
			return nil, false, nil
		}
		return rs[0].Expressions[0].Value, true, nil
	}
	if value, defined, err := query("data." + dataRef + ".allow"); err != nil {
		resp.Errors = []Error{{Message: err.Error()}}
		return resp, nil
	} else if defined {
		allow, ok := value.(bool)
		if !ok {
			resp.Errors = []Error{{Message: "allow must be a boolean"}}
			return resp, nil
		}
		resp.Allow = &allow
	}
	if value, defined, err := query("[data." + dataRef + ".rowFilters, type_name(data." + dataRef + ".rowFilters)]"); err != nil {
		resp.Errors = []Error{{Message: err.Error()}}
		return resp, nil
	} else if defined {
		pair, ok := value.([]any)
		if !ok || len(pair) != 2 || pair[1] != "set" {
			resp.Errors = []Error{{Message: "rowFilters must be a set of objects with an expression string"}}
			return resp, nil
		}
		filters, err := parseRowFilters(pair[0])
		if err != nil {
			resp.Errors = []Error{{Message: err.Error()}}
			return resp, nil
		}
		resp.RowFilters = filters
	}
	if value, defined, err := query("data." + dataRef + ".columnMask"); err != nil {
		resp.Errors = []Error{{Message: err.Error()}}
		return resp, nil
	} else if defined {
		mask, err := parseColumnMask(value)
		if err != nil {
			resp.Errors = []Error{{Message: err.Error()}}
			return resp, nil
		}
		resp.ColumnMask = mask
	}
	return resp, nil
}

func parseRowFilters(value any) ([]RowFilter, error) {
	items, ok := value.([]any)
	if !ok {
		return nil, errors.New("rowFilters must be a set of objects with an expression string")
	}
	out := make([]RowFilter, 0, len(items))
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, errors.New("rowFilters must be a set of objects with an expression string")
		}
		if _, hasIdentity := obj["identity"]; hasIdentity {
			return nil, errors.New("rowFilters identity is not supported; write the rule for the caller's identity")
		}
		expr, ok := obj["expression"].(string)
		if !ok {
			return nil, errors.New("each rowFilters entry must have an expression string")
		}
		out = append(out, RowFilter{Expression: expr})
	}
	slices.SortFunc(out, func(a, b RowFilter) int { return strings.Compare(a.Expression, b.Expression) })
	return out, nil
}

func parseColumnMask(value any) (*ColumnMask, error) {
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("columnMask must be an object with an expression string")
	}
	if _, hasIdentity := obj["identity"]; hasIdentity {
		return nil, errors.New("columnMask identity is not supported; write the rule for the caller's identity")
	}
	expr, ok := obj["expression"].(string)
	if !ok {
		return nil, errors.New("columnMask must have an expression string")
	}
	return &ColumnMask{Expression: expr}, nil
}
