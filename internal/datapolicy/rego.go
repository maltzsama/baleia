package datapolicy

import (
	"time"

	"github.com/google/uuid"
)

// RegoPackagePrefix is the package a catalog's hosted Rego must declare:
// catalogs.<catalog> (ADR 0034). It is the one name Baleia adds; the rest of
// the file is Trino's contract.
const RegoPackagePrefix = "catalogs."

// RegoPackage returns the package a catalog's Rego must declare from the
// catalog's name.
func RegoPackage(catalogName string) string { return RegoPackagePrefix + catalogName }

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
	Version         int64
	UpdatedBy       uuid.UUID
	UpdatedAt       time.Time
}

// CatalogRego is a catalog's Rego as published in a revision: the file and
// the package the adapter dispatches to.
type CatalogRego struct {
	Package string `json:"package"`
	Policy  string `json:"policy"`
	Tests   string `json:"tests,omitempty"`
}
