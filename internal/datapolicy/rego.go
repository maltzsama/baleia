package datapolicy

import (
	"strings"
	"time"

	"github.com/google/uuid"
)

// RegoPackagePrefix is the package a catalog's hosted Rego must declare:
// catalogs.<catalog> (ADR 0034). It is the one name Baleia adds; the rest of
// the file is Trino's contract.
const RegoPackagePrefix = "catalogs."

// RegoPackageRoot is the fixed first segment of a hosted Rego package, used
// when the catalog name needs bracket notation (catalogs["my-lake"]).
const RegoPackageRoot = "catalogs"

// RegoError is one error of a catalog's Rego, at its line when OPA reported
// one.
type RegoError struct {
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
	Message string `json:"message"`
}

// RegoDraft is a catalog's hosted Rego and its tests (ADR 0034). Validation and
// Errors are the outcome of the worker's last check of Policy and Tests.
type RegoDraft struct {
	CatalogID       uuid.UUID
	Package         string
	Policy          string
	Tests           string
	TestUser        string
	ProtectedSchema string
	ProtectedTable  string
	Validation      Validation
	Errors          []RegoError
	RegoAllow       bool
	Version         int64
	// Generation is a per-draft identity that a delete and re-save never reuse,
	// so a validation result in flight cannot attach to a replacement draft.
	Generation string
	UpdatedBy  uuid.UUID
	UpdatedAt  time.Time
}

// CatalogRego is a catalog's Rego as published in a revision: the file and
// the package the adapter dispatches to.
type CatalogRego struct {
	Package string `json:"package"`
	Policy  string `json:"policy"`
	Tests   string `json:"tests,omitempty"`
	Allow   bool   `json:"allow,omitempty"`
}

// regoIdentifier reports whether s is a plain Rego identifier (a package
// segment that needs no quotes).
func regoIdentifier(s string) bool {
	if s == "" || !((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z') || s[0] == '_') {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

// RegoPackage returns the package a catalog's Rego must declare for a catalog
// name: catalogs.<name>, or catalogs["name"] when name is not a Rego
// identifier. Quotes and backslashes in the bracket form are escaped, so the
// declared package round-trips to the name.
func RegoPackage(catalogName string) string {
	if regoIdentifier(catalogName) {
		return RegoPackagePrefix + catalogName
	}
	return RegoPackageRoot + `["` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(catalogName) + `"]`
}

// RegoPackageSuffix is the catalog name part of a package built by RegoPackage.
func RegoPackageSuffix(pkg string) string {
	if rest, ok := strings.CutPrefix(pkg, RegoPackagePrefix); ok {
		if name, ok := strings.CutPrefix(rest, `["`); ok {
			return strings.NewReplacer(`\\`, `\`, `\"`, `"`).Replace(strings.TrimSuffix(name, `"]`))
		}
		return rest
	}
	if rest, ok := strings.CutPrefix(pkg, RegoPackageRoot+`["`); ok {
		return strings.NewReplacer(`\\`, `\`, `\"`, `"`).Replace(strings.TrimSuffix(rest, `"]`))
	}
	return ""
}
