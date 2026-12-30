package datapolicy

import "fmt"

// SharedWarehouseError refuses a change that would leave a catalog with
// published policies on one warehouse with another catalog, which is a way
// around its policies (ADR 0033). It names both; Other is the one the change
// does not touch.
type SharedWarehouseError struct{ Catalog, Other string }

func (e *SharedWarehouseError) Error() string {
	return fmt.Sprintf("catalogs %q and %q would share a warehouse, and a catalog with data policies must be alone on its own", e.Catalog, e.Other)
}
