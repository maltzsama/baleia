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

// tableUUIDRequirement asserts the table's uuid, so a table dropped and
// recreated between the read and the commit refuses the commit.
type tableUUIDRequirement struct {
	Type string `json:"type"`
	UUID string `json:"uuid"`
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
// was built against (ADR 0033). A concurrent change of the schema, or a table
// dropped and recreated, refuses the commit with a StatusError of 409 so the
// caller can re-read and re-apply.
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
	if update.TableUUID != "" {
		req.Requirements = append(req.Requirements, tableUUIDRequirement{Type: "assert-table-uuid", UUID: update.TableUUID})
	}
	if len(update.SetProperties) > 0 {
		req.Updates = append(req.Updates, tableUpdate{Action: "set-properties", Updates: update.SetProperties})
	}
	if len(update.RemoveProperties) > 0 {
		req.Updates = append(req.Updates, tableUpdate{Action: "remove-properties", Removals: update.RemoveProperties})
	}
	return u.c.post(ctx, "update table", path, req, nil)
}
