# METADATA
# title: Starting point for your own OPA with Trino and Baleia
# description: |
#   Row filters and column masks for an organization that runs its own OPA.
#   It answers the OPA access control of Trino 484; point the plugin at:
#     opa.policy.uri                      /v1/data/acme/trino/allow
#     opa.policy.batched-uri              /v1/data/acme/trino/batch
#     opa.policy.row-filters-uri          /v1/data/acme/trino/row_filters
#     opa.policy.column-masking-uri       /v1/data/acme/trino/column_mask
#     opa.policy.batch-column-masking-uri /v1/data/acme/trino/batch_column_masks
#   Set all five: Trino reads a missing filter or mask as "none".
#
#   Copy it, rename the package and replace the example rules. It reads:
#     data.acme.trusted  Baleia's trusted identities: ["baleia_admin", "baleia"]
#     data.acme.groups   Trino user -> groups: {"u_<uuid>": ["privacy"]}
#     data.acme.tags     catalog -> schema -> table -> column -> tags. Every
#                        column has an entry, [] when it has no tags.
#   The guide is docs/external-opa.md.
package acme.trino

import rego.v1

user := input.context.identity.user

# Sync, table health and maintenance run as these. A filter would make a
# rewrite drop rows, so they are never filtered or masked.
trusted if user in data.acme.trusted

in_group(name) if name in data.acme.groups[user]

default allow := false

allow if trusted

# Missing data would mean missing masks, so nobody gets in without it. A user
# the data does not know is denied too.
allow if {
	is_object(data.acme.tags)
	user in object.keys(data.acme.groups)
	input.action.operation != "ImpersonateUser"
	not side_door
}

# Metadata tables that carry column values: file bounds and partition values.
side_door if {
	parts := split(input.action.resource.table.tableName, "$")
	parts[1] in {"files", "entries", "all_files", "all_entries", "partitions", "manifests", "all_manifests"}
}

# Iceberg's table function that returns changed rows, called directly or by a
# view.
side_door if input.action.resource.function.functionName == "table_changes"

# The indexes the user may see in a listing. Who may see which table is not
# decided here, so it is all or none.
batch contains i if {
	allow
	input.action.operation != "FilterColumns"
	some i, _ in input.action.filterResources
}

# For FilterColumns Trino sends one table and reads the indexes against its
# columns.
batch contains i if {
	allow
	input.action.operation == "FilterColumns"
	some i, _ in input.action.filterResources[0].table.columns
}

# Example: only the group global-sales sees the orders of every region.
row_filters contains {"expression": "region = 'BR'"} if {
	not trusted
	table := input.action.resource.table
	[table.catalogName, table.schemaName, table.tableName] == ["lake", "sales", "orders"]
	not in_group("global-sales")
}

tags(column) := data.acme.tags[column.catalogName][column.schemaName][column.tableName][column.columnName]

# Keep this a rule of its own: in "not is_array(tags(column))" OPA evaluates
# tags(column) outside the "not", and a column without an entry gets no mask.
listed(column) if is_array(tags(column))

# Example: only the group privacy sees the columns tagged pii.
masked(column) if {
	"pii" in tags(column)
	not in_group("privacy")
}

# A column the data does not list, or lists with something other than a list
# of tags, is hidden from every group. Trino's own hidden columns ($path) are
# not: a mask on them blocks writes.
masked(column) if {
	not listed(column)
	not startswith(column.columnName, "$")
	not describes_tables(column)
}

# Tables that describe other tables and hold none of their values. SHOW TABLES
# and SHOW COLUMNS read information_schema, which Trino's own file-based
# access control does not mask either.
describes_tables(column) if column.schemaName == "information_schema"

describes_tables(column) if {
	parts := split(column.tableName, "$")
	parts[1] in {"history", "metadata_log_entries", "properties", "refs", "snapshots"}
}

column_mask := {"expression": "NULL"} if {
	not trusted
	masked(input.action.resource.column)
}

batch_column_masks contains {"index": i, "viewExpression": {"expression": "NULL"}} if {
	not trusted
	some i, resource in input.action.filterResources
	masked(resource.column)
}
