// Package internal holds module-wide architecture tests (docs/adr/0007).
package internal

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// guardedConstructor is a function that opens an engine, driver or database
// connection and may only be called from the files a rule allows.
type guardedConstructor struct {
	importPath string
	name       string
}

type constructionRule struct {
	constructors []guardedConstructor
	// allowed lists module-relative path prefixes (a directory ends in "/").
	allowed []string
	// offenders lists files that still break the rule, each with the issue
	// that removes it. The list may only shrink: an entry that no longer
	// offends fails the test so it gets deleted.
	offenders map[string]string
}

// wiringSites are the only places that construct adapters (ADR 0007):
// internal/app builds the graph the API and the worker share (#362), and the
// worker adds its Lens monitor. The e2e seed (build tag e2e, never shipped) is
// a test-only composition root: it registers the smoke's Trino catalog the way
// a binding does.
var wiringSites = []string{"internal/app/app.go", "cmd/worker/main.go", "cmd/e2e-seed/"}

var constructionRules = []constructionRule{
	{
		constructors: []guardedConstructor{
			{"github.com/maltzsama/baleia/internal/trino", "New"},
			{"github.com/maltzsama/baleia/internal/trino", "NewWithHTTPClient"},
		},
		// The Trino provider owns a client for metadata reads and pings.
		allowed: append([]string{"internal/queryengine/", "internal/bindings/", "internal/connections/trino/"}, wiringSites...),
	},
	{
		// Baleia's own database is opened by the binaries and the migrator;
		// engine and provider packages open user databases.
		constructors: []guardedConstructor{
			{"database/sql", "Open"},
			{"database/sql", "OpenDB"},
			{"github.com/jackc/pgx/v5", "Connect"},
			{"github.com/jackc/pgx/v5", "ConnectConfig"},
			{"github.com/jackc/pgx/v5/pgxpool", "New"},
			{"github.com/jackc/pgx/v5/pgxpool", "NewWithConfig"},
		},
		// internal/dbpool is the binaries' helper for Baleia's own pool (#87);
		// internal/testdb opens throwaway databases for tests only.
		allowed: []string{"cmd/", "internal/migrate/", "internal/dbpool/", "internal/testdb/", "internal/queryengine/", "internal/connections/"},
	},
}

// skippedDirs are not part of the Go module's production code.
var skippedDirs = map[string]bool{
	".git": true, ".plugin": true, "node_modules": true, "tmp": true, "web": true, "testdata": true,
}

func TestAdapterConstructionOnlyInWiring(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}

	calls := map[guardedConstructor][]string{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skippedDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		for _, c := range guardedCalls(t, path) {
			calls[c] = append(calls[c], rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, rule := range constructionRules {
		offending := map[string]bool{}
		for _, c := range rule.constructors {
			for _, file := range calls[c] {
				if isAllowed(file, rule.allowed) {
					continue
				}
				offending[file] = true
				if _, known := rule.offenders[file]; !known {
					t.Errorf("%s calls %s.%s; construct it at a wiring site (%s) and inject it (docs/adr/0007-dispatch-and-wiring.md)",
						file, c.importPath, c.name, strings.Join(wiringSites, ", "))
				}
			}
		}
		stale := make([]string, 0, len(rule.offenders))
		for file := range rule.offenders {
			if !offending[file] {
				stale = append(stale, file)
			}
		}
		sort.Strings(stale)
		for _, file := range stale {
			t.Errorf("%s no longer constructs a guarded adapter; remove it from the offenders list (%s)", file, rule.offenders[file])
		}
	}
}

// guardedCalls returns every guarded constructor called in the file, resolved
// through the file's imports so aliases are caught.
func guardedCalls(t *testing.T, path string) []guardedConstructor {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}

	imports := map[string]string{}
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatalf("%s: import %s: %v", path, imp.Path.Value, err)
		}
		name := p[strings.LastIndex(p, "/")+1:]
		if strings.HasPrefix(name, "v") && strings.Count(p, "/") > 0 {
			// Major-version suffix: github.com/jackc/pgx/v5 is package pgx.
			if _, err := strconv.Atoi(name[1:]); err == nil {
				trimmed := p[:strings.LastIndex(p, "/")]
				name = trimmed[strings.LastIndex(trimmed, "/")+1:]
			}
		}
		if imp.Name != nil {
			name = imp.Name.Name
		}
		imports[name] = p
	}

	var found []guardedConstructor
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		if p, ok := imports[pkg.Name]; ok {
			found = append(found, guardedConstructor{p, sel.Sel.Name})
		}
		return true
	})
	return found
}

func isAllowed(file string, allowed []string) bool {
	for _, a := range allowed {
		if file == a || (strings.HasSuffix(a, "/") && strings.HasPrefix(file, a)) {
			return true
		}
	}
	return false
}

// moduleImports maps every production .go file (module-relative) to its
// import paths.
func moduleImports(t *testing.T) map[string][]string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skippedDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			out[filepath.ToSlash(rel)] = append(out[filepath.ToSlash(rel)], p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestNoDriversOutsideAdapters: database and engine drivers are imported only
// by the adapter and provider packages that own them (docs/adr/0002, #20).
// pgx is also Baleia's own database driver and is guarded by
// TestAdapterConstructionOnlyInWiring instead.
func TestNoDriversOutsideAdapters(t *testing.T) {
	t.Parallel()
	drivers := []string{
		"github.com/go-sql-driver/mysql",
		"github.com/microsoft/go-mssqldb",
		"github.com/sijms/go-ora",
		"modernc.org/sqlite",
		"github.com/ClickHouse/",
		"github.com/apache/arrow-go/v18/arrow/flight",
	}
	adapter := func(file string) bool {
		for _, root := range []string{"internal/queryengine/", "internal/connections/"} {
			rest, ok := strings.CutPrefix(file, root)
			if ok && strings.Contains(rest, "/") { // a kind's own package, not the contract
				return true
			}
		}
		return false
	}
	for file, imports := range moduleImports(t) {
		if adapter(file) {
			continue
		}
		for _, imp := range imports {
			for _, drv := range drivers {
				if strings.HasPrefix(imp, drv) {
					t.Errorf("%s imports the driver %s; only internal/queryengine/<kind> and internal/connections/<kind> may", file, imp)
				}
			}
		}
	}
}

// trinoInDomain lists domain files allowed to import internal/trino. It is
// empty: the domain runs SQL through internal/queryengine, catalog DDL
// through internal/bindings/trino and monitoring through
// internal/trino/monitor. Keep it empty.
var trinoInDomain = map[string]string{}

// TestNoTrinoImportsInDomain: internal/api and internal/temporal run SQL
// through internal/queryengine, never through the Trino client.
func TestNoTrinoImportsInDomain(t *testing.T) {
	t.Parallel()
	const trinoPkg = "github.com/maltzsama/baleia/internal/trino"
	offending := map[string]bool{}
	for file, imports := range moduleImports(t) {
		if !strings.HasPrefix(file, "internal/api/") && !strings.HasPrefix(file, "internal/temporal/") {
			continue
		}
		for _, imp := range imports {
			if imp != trinoPkg {
				continue
			}
			offending[file] = true
			if _, known := trinoInDomain[file]; !known {
				t.Errorf("%s imports internal/trino; run SQL through internal/queryengine", file)
			}
		}
	}
	for file, issue := range trinoInDomain {
		if !offending[file] {
			t.Errorf("%s no longer imports internal/trino; remove it from trinoInDomain (%s)", file, issue)
		}
	}
}

// executionPath is the code that runs an execution's statements (#27).
var executionPath = []string{
	"internal/temporal/activities/activities.go",
	"internal/temporal/activities/execute_script.go",
	"internal/temporal/workflows/workflows.go",
}

// TestNoTrinoInExecutionPath: the execution path runs any engine through
// internal/queryengine; it imports no Trino package, not even the adapter.
func TestNoTrinoInExecutionPath(t *testing.T) {
	t.Parallel()
	imports := moduleImports(t)
	for _, file := range executionPath {
		got, ok := imports[file]
		if !ok {
			t.Errorf("%s not found; update executionPath", file)
			continue
		}
		for _, imp := range got {
			if strings.HasPrefix(imp, "github.com/maltzsama/baleia/internal/trino") ||
				strings.HasPrefix(imp, "github.com/maltzsama/baleia/internal/queryengine/trino") {
				t.Errorf("%s imports %s; the execution path is engine-neutral", file, imp)
			}
		}
	}
}

// goSources calls fn for every production Go file of the module with its
// module-relative path.
func goSources(t *testing.T, fn func(rel string, f *ast.File)) {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skippedDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		fn(filepath.ToSlash(rel), f)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestGateNotCapabilityDriven: the editor gate is a policy on users, never
// derived from what an engine supports (#14).
func TestGateNotCapabilityDriven(t *testing.T) {
	t.Parallel()
	goSources(t, func(rel string, f *ast.File) {
		if !strings.HasPrefix(rel, "internal/temporal/") && !strings.HasPrefix(rel, "internal/policy/") {
			return
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && id.Name == "SupportsCatalogDDL" {
				t.Errorf("%s refers to SupportsCatalogDDL; editor policy must not depend on capabilities", rel)
			}
			return true
		})
	})
}

var limitClause = regexp.MustCompile(`(?i)\bLIMIT\s+([0-9]|\$|\?|\{|%|:)`)

// TestSQLDialectsOwnLimit: row limits are dialect SQL (LIMIT, TOP, FETCH
// FIRST). Only internal/dialect, a provider's own package (which speaks one
// engine), generated queries and the audit subsystem (which reads Baleia's own
// Postgres, not a user engine) may spell one.
func TestSQLDialectsOwnLimit(t *testing.T) {
	t.Parallel()
	allowed := func(rel string) bool {
		if strings.HasPrefix(rel, "internal/dialect/") || strings.HasPrefix(rel, "internal/db/") {
			return true
		}
		// The audit export (#50) reads audit_events in Baleia's own database:
		// its LIMIT is not dialect SQL and needs no engine dialect.
		if strings.HasPrefix(rel, "internal/audit/") {
			return true
		}
		// The partitioning adapters (ADR 0024) each author one engine's DDL,
		// including its LIMIT, so they are per-engine dialect code too.
		if strings.HasPrefix(rel, "internal/persistence/") {
			return true
		}
		rest, ok := strings.CutPrefix(rel, "internal/connections/")
		return ok && strings.Contains(rest, "/")
	}
	goSources(t, func(rel string, f *ast.File) {
		if allowed(rel) {
			return
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && limitClause.MatchString(lit.Value) {
				t.Errorf("%s spells a LIMIT clause; use the engine's dialect (PreviewSQL/Limit)", rel)
			}
			return true
		})
	})
}

var catalogPropertyRe = regexp.MustCompile(`"(iceberg\.rest-catalog\.|iceberg\.catalog\.type|connection-url|connection-user|connection-password|hive\.metastore|fs\.s3\.)`)

// TestProjectionOnlyInBinders: engine catalog properties are written only by
// binders (#80); providers and handlers never spell them.
func TestProjectionOnlyInBinders(t *testing.T) {
	t.Parallel()
	goSources(t, func(rel string, f *ast.File) {
		if strings.HasPrefix(rel, "internal/bindings/") {
			return
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && catalogPropertyRe.MatchString(lit.Value) {
				t.Errorf("%s spells the catalog property %s; projections live in internal/bindings/<engine>", rel, lit.Value)
			}
			return true
		})
	})
}

// TestNoInitInEngines: engine kinds are listed explicitly by internal/engines
// and injected (#364); an adapter never registers itself from init().
func TestNoInitInEngines(t *testing.T) {
	t.Parallel()
	goSources(t, func(rel string, f *ast.File) {
		if !strings.HasPrefix(rel, "internal/queryengine/") && !strings.HasPrefix(rel, "internal/engines/") {
			return
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "init" {
				t.Errorf("%s declares init(); export a queryengine.KindSpec and list it in internal/engines", rel)
			}
		}
	})
}

// TestNoDefaultServeMux: importing net/http/pprof (internal/obs, #380) puts
// the runtime profiles on http.DefaultServeMux, so no server may serve that
// mux: the profiles stay on the opt-in BALEIA_PPROF_ADDR listener.
func TestNoDefaultServeMux(t *testing.T) {
	t.Parallel()
	isHTTP := func(e ast.Expr, name string) bool {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		pkg, ok := sel.X.(*ast.Ident)
		return ok && pkg.Name == "http" && sel.Sel.Name == name
	}
	isNil := func(e ast.Expr) bool {
		id, ok := e.(*ast.Ident)
		return ok && id.Name == "nil"
	}
	goSources(t, func(rel string, f *ast.File) {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if isHTTP(n, "DefaultServeMux") {
					t.Errorf("%s uses http.DefaultServeMux", rel)
				}
			case *ast.CallExpr:
				switch {
				case isHTTP(n.Fun, "Handle"), isHTTP(n.Fun, "HandleFunc"):
					t.Errorf("%s registers on http.DefaultServeMux; use a mux of its own", rel)
				case (isHTTP(n.Fun, "ListenAndServe") || isHTTP(n.Fun, "Serve")) && len(n.Args) == 2 && isNil(n.Args[1]):
					t.Errorf("%s serves http.DefaultServeMux (nil handler)", rel)
				}
			case *ast.CompositeLit:
				if !isHTTP(n.Type, "Server") {
					return true
				}
				for _, el := range n.Elts {
					if kv, ok := el.(*ast.KeyValueExpr); ok {
						if id, ok := kv.Key.(*ast.Ident); ok && id.Name == "Handler" && !isNil(kv.Value) {
							return true
						}
					}
				}
				t.Errorf("%s builds an http.Server without a handler: it would serve http.DefaultServeMux", rel)
			}
			return true
		})
	})
}

// fileImports maps a file's package aliases to their import paths, resolving
// the same major-version suffixes guardedCalls does.
func fileImports(f *ast.File) map[string]string {
	imports := map[string]string{}
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		name := p[strings.LastIndex(p, "/")+1:]
		if strings.HasPrefix(name, "v") && strings.Count(p, "/") > 0 {
			if _, err := strconv.Atoi(name[1:]); err == nil {
				trimmed := p[:strings.LastIndex(p, "/")]
				name = trimmed[strings.LastIndex(trimmed, "/")+1:]
			}
		}
		if imp.Name != nil {
			name = imp.Name.Name
		}
		imports[name] = p
	}
	return imports
}

// isExecscopeCall reports whether e is a call of execscope's name through alias.
func isExecscopeCall(e ast.Expr, alias, name string) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == alias && sel.Sel.Name == name
}

// TestSessionScopeFromExecscope: a session's workspace catalog scope is the
// guard's deny-by-default surface (ADR 0018 §5), so the only way to build its
// re-resolving source is execscope.For. A hand-rolled AllowedCatalogsSource
// could widen the scope, and a fixed AllowedCatalogs allowlist is allowed only
// for a single, explicitly-authorized catalog (the legacy explorer, removed in
// #704). internal/queryengine defines and consumes the field.
func TestSessionScopeFromExecscope(t *testing.T) {
	t.Parallel()
	const execscopePkg = "github.com/maltzsama/baleia/internal/execscope"
	// fixedScopeAllowed lists the files that may set a fixed AllowedCatalogs,
	// each with the single catalog it authorized: the legacy explorer (#704
	// removes the route). Nothing else may spell a fixed allowlist.
	fixedScopeAllowed := map[string]bool{
		"internal/api/handlers_catalog_connections.go": true,
	}
	// scoped reports a source built by execscope. ForCatalog serves only the
	// check of one catalog on an engine, for a caller who may write its binding:
	// there is no workspace to take a scope from.
	scoped := func(rel string, e ast.Expr, alias string) bool {
		return isExecscopeCall(e, alias, "For") ||
			rel == "internal/api/handlers_engine_catalogs.go" && isExecscopeCall(e, alias, "ForCatalog")
	}
	goSources(t, func(rel string, f *ast.File) {
		if strings.HasPrefix(rel, "internal/queryengine/") {
			return
		}
		alias := ""
		for name, path := range fileImports(f) {
			if path == execscopePkg {
				alias = name
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CompositeLit:
				for _, el := range n.Elts {
					kv, ok := el.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					key, ok := kv.Key.(*ast.Ident)
					if !ok {
						continue
					}
					switch key.Name {
					case "AllowedCatalogsSource":
						if !scoped(rel, kv.Value, alias) {
							t.Errorf("%s sets AllowedCatalogsSource outside execscope.For", rel)
						}
					case "AllowedCatalogs":
						if !fixedScopeAllowed[rel] {
							t.Errorf("%s sets a fixed AllowedCatalogs allowlist; the scope must come from execscope.For", rel)
						}
					}
				}
			case *ast.AssignStmt:
				for i, lhs := range n.Lhs {
					sel, ok := lhs.(*ast.SelectorExpr)
					if !ok {
						continue
					}
					switch sel.Sel.Name {
					case "AllowedCatalogsSource":
						if i >= len(n.Rhs) || !scoped(rel, n.Rhs[i], alias) {
							t.Errorf("%s assigns AllowedCatalogsSource outside execscope.For", rel)
						}
					case "AllowedCatalogs":
						if !fixedScopeAllowed[rel] {
							t.Errorf("%s assigns a fixed AllowedCatalogs allowlist; the scope must come from execscope.For", rel)
						}
					}
				}
			}
			return true
		})
	})
}

// catalogScopeFiles are the GORM store files that may name
// workspace_catalog_grants directly: grant CRUD, the agent's workspace-scoped
// check, the workspace target/listing reads, and the impact counts. Everything
// else must read the scope through baleia_workspace_catalog_ids (ADR 0018
// §4.2). The queries moved from db/queries to the GORM store; a new file that
// names the table must be added here deliberately.
var catalogScopeFiles = map[string]bool{
	"grants.go":         true,
	"access.go":         true,
	"catalogs.go":       true,
	"workspaces.go":     true,
	"querier_compat.go": true,
}

// TestCatalogScopeSingleSource: the workspace catalog scope is read in one SQL
// function (baleia_workspace_catalog_ids); a query that names
// workspace_catalog_grants directly would let a caller filter differently (the
// old per-user / personal auto-reach bug). Only grant CRUD and the workspace/
// agent scope reads may name the table.
func TestCatalogScopeSingleSource(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "internal", "store", "repo")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "workspace_catalog_grants") {
			continue
		}
		if !catalogScopeFiles[e.Name()] {
			t.Errorf("%s names workspace_catalog_grants; read the scope through baleia_workspace_catalog_ids", e.Name())
		}
	}
}

// TestResultObjectsOnlyThroughResultstore: stored query results are encrypted,
// so only internal/resultstore reads, writes, lists or deletes them. Anything
// else that reached the object would answer with ciphertext, store rows in the
// clear, or delete what retention must not.
func TestResultObjectsOnlyThroughResultstore(t *testing.T) {
	t.Parallel()
	owns := func(rel string, dirs ...string) bool {
		for _, d := range dirs {
			if strings.HasPrefix(rel, d) {
				return true
			}
		}
		return false
	}
	goSources(t, func(rel string, f *ast.File) {
		// The adapter, its one encrypted client, and the config that keeps
		// cold copies away from the prefix.
		if owns(rel, "internal/storage/", "internal/resultstore/") {
			return
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.BasicLit:
				if n.Kind == token.STRING && strings.Contains(n.Value, "query-results") && rel != "internal/config/retention.go" {
					t.Errorf("%s names the result prefix; stored results are reached through internal/resultstore", rel)
				}
			case *ast.SelectorExpr:
				switch n.Sel.Name {
				case "ResultPrefix", "ListResults", "DeleteResults":
					t.Errorf("%s uses %s; only internal/resultstore does", rel, n.Sel.Name)
				case "NewReaderAt", "PutStream":
					t.Errorf("%s calls %s on object storage; stored results are reached through internal/resultstore", rel, n.Sel.Name)
				case "GetReader":
					// The data policy bundles are objects of their own.
					if !owns(rel, "internal/datapolicy/") {
						t.Errorf("%s calls GetReader on object storage; stored results are reached through internal/resultstore", rel)
					}
				case "Get", "Put", "Has":
					// The same calls on the storage client, by the names the
					// code gives it.
					if x, ok := n.X.(*ast.SelectorExpr); ok && (x.Sel.Name == "s3" || x.Sel.Name == "Storage") {
						t.Errorf("%s calls %s.%s; stored results are reached through internal/resultstore", rel, x.Sel.Name, n.Sel.Name)
					}
				}
			}
			return true
		})
	})
}
