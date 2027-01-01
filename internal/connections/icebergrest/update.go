package icebergrest

import (
	"context"
	"net/url"

	"github.com/maltzsama/baleia/internal/connections"
)

// Updater commits table updates through the Iceberg REST catalog. It shares
// the client of a reader and maps catalog names to warehouses the same way.
type Updater struct {
	c           *Client
	warehouseOf func(string) string
}

// Updater returns a TableUpdater over the warehouses warehouseOf maps.
func (c *Client) Updater(warehouseOf func(string) string) *Updater {
	return &Updater{c: c, warehouseOf: warehouseOf}
}

// tableIdentifier names a table in a commit.
type tableIdentifier struct {
	Namespace []string `json:"namespace"`
	Name      string   `json:"name"`
}

// currentSchemaRequirement asserts the table's current schema id. The spec
// requires current-schema-id even when it is 0 (a table whose schema never
// changed), so a commit always carries it.
type currentSchemaRequirement struct {
	Type            string `json:"type"`
	CurrentSchemaID int    `json:"current-schema-id"`
}

// refSnapshotRequirement asserts the snapshot a ref points at: the ref ("main"
// by default) and its snapshot id, null when the ref has no snapshot yet. A
// commit always carries it, so a concurrent commit that changes the snapshot
// refuses this one.
type refSnapshotRequirement struct {
	Type       string `json:"type"`
	Ref        string `json:"ref"`
	SnapshotID *int64 `json:"snapshot-id"`
}

// tableUpdate is one change of a table's properties.
type tableUpdate struct {
	Action   string            `json:"action"`
	Updates  map[string]string `json:"updates,omitempty"`
	Removals []string          `json:"removals,omitempty"`
}

type updateTableRequest struct {
	Identifier   tableIdentifier `json:"identifier"`
	Requirements []any           `json:"requirements"`
	Updates      []tableUpdate   `json:"updates"`
}

// UpdateTable commits the property changes of update, asserting the state it
// was built against (ADR 0033). A concurrent change of the table refuses the
// commit with a StatusError of 409 so the caller can re-read and re-apply.
func (u *Updater) UpdateTable(ctx context.Context, update connections.TableUpdate) error {
	root, err := u.c.root(ctx, u.warehouseOf(update.Ref.Catalog))
	if err != nil {
		return beforeRequest{err}
	}
	path := root + "/namespaces/" + encodeNamespace(update.Ref.Namespace) + "/tables/" + url.PathEscape(update.Ref.Name)

	req := updateTableRequest{
		Identifier: tableIdentifier{Namespace: update.Ref.Namespace, Name: update.Ref.Name},
	}
	req.Requirements = append(req.Requirements, currentSchemaRequirement{Type: "assert-current-schema-id", CurrentSchemaID: update.CurrentSchemaID})
	req.Requirements = append(req.Requirements, refSnapshotRequirement{Type: "assert-ref-snapshot-id", Ref: "main", SnapshotID: update.RefSnapshotID})
	if len(update.SetProperties) > 0 {
		req.Updates = append(req.Updates, tableUpdate{Action: "set-properties", Updates: update.SetProperties})
	}
	if len(update.RemoveProperties) > 0 {
		req.Updates = append(req.Updates, tableUpdate{Action: "remove-properties", Removals: update.RemoveProperties})
	}
	return u.c.post(ctx, "update table", path, req, nil)
}
