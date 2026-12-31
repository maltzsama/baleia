# METADATA
# title: Baleia data policies (Trino adapter)
# description: |
#   Translates the input of Trino's OPA access control (plugin trino-opa,
#   Trino 484) into baleia.core decisions. Point the plugin at:
#     opa.policy.uri                      /v1/data/baleia/trino/allow
#     opa.policy.batched-uri              /v1/data/baleia/trino/batch
#     opa.policy.row-filters-uri          /v1/data/baleia/trino/row_filters
#     opa.policy.column-masking-uri       /v1/data/baleia/trino/column_mask
#     opa.policy.batch-column-masking-uri /v1/data/baleia/trino/batch_column_masks
#   All five are required: Trino treats an unset row-filters URI as "no
#   filter".
package baleia.trino

import rego.v1

import data.baleia.core

identity := input.context.identity.user

# A catalog's hosted Rego (ADR 0034) answers from its own package
# catalogs.<suffix>; rego_package is undefined for a catalog that uses the
# form, which keeps using baleia.core.
rego_package(catalog) := suffix if {
	suffix := core.bundle.rego[catalog].suffix
}

rego_has_allow(catalog) if {
	core.bundle.rego[catalog].allow == true
}

# request_catalogs is every catalog a request names: its resource, or the
# filter resources of a batch request.
request_catalogs contains name if {
	name := input.action.resource.catalog.name
}

request_catalogs contains name if {
	some field in ["table", "column", "schema", "function", "view", "catalogSessionProperty"]
	name := input.action.resource[field].catalogName
}

request_catalogs contains name if {
	some resource in input.action.filterResources
	some field in ["table", "column", "schema", "function", "view", "catalogSessionProperty"]
	name := resource[field].catalogName
}

request_catalogs contains name if {
	some resource in input.action.filterResources
	name := resource.catalog.name
}

# rego_denies: a catalog's Rego allow is optional and can only deny. Trusted
# identities never reach it.
rego_denies if {
	not core.trusted(identity)
	some catalog in request_catalogs
	rego_has_allow(catalog)
	suffix := rego_package(catalog)
	not data.catalogs[suffix].allow
}

rego_denies if {
	not core.trusted(identity)
	some catalog in request_catalogs
	rego_has_allow(catalog)
	suffix := rego_package(catalog)
	value := data.catalogs[suffix].allow
	value != true
}

# rego_resource_denies is rego_denies for one resource of a batch request: the
# catalog's allow is asked with the resource as the action's resource.
rego_resource_denies(resource) if {
	not core.trusted(identity)
	some field in ["table", "column", "schema", "function", "view", "catalogSessionProperty"]
	catalog := resource[field].catalogName
	rego_has_allow(catalog)
	suffix := rego_package(catalog)
	with_resource := object.union(input, {"action": object.union(input.action, {"resource": resource})})
	not data.catalogs[suffix].allow with input as with_resource
}

rego_resource_denies(resource) if {
	not core.trusted(identity)
	some field in ["table", "column", "schema", "function", "view", "catalogSessionProperty"]
	catalog := resource[field].catalogName
	rego_has_allow(catalog)
	suffix := rego_package(catalog)
	with_resource := object.union(input, {"action": object.union(input.action, {"resource": resource})})
	value := data.catalogs[suffix].allow with input as with_resource
	value != true
}

rego_resource_denies(resource) if {
	not core.trusted(identity)
	catalog := resource.catalog.name
	rego_has_allow(catalog)
	suffix := rego_package(catalog)
	with_resource := object.union(input, {"action": object.union(input.action, {"resource": resource})})
	not data.catalogs[suffix].allow with input as with_resource
}

rego_resource_denies(resource) if {
	not core.trusted(identity)
	catalog := resource.catalog.name
	rego_has_allow(catalog)
	suffix := rego_package(catalog)
	with_resource := object.union(input, {"action": object.union(input.action, {"resource": resource})})
	value := data.catalogs[suffix].allow with input as with_resource
	value != true
}

default allow := false

allow if {
	core.allow(identity)
	not side_door
	not rego_denies
}

# side_door is a statement that reads a policied table's values under another
# name, where no filter or mask applies. Trusted identities are exempt, so
# table health and maintenance keep them.
#   - Metadata tables that carry column values: file and manifest bounds,
#     partition values and statistics, readable metrics. The structural ones
#     ($history, $refs, $snapshots, $properties, $metadata_log_entries) stay
#     readable, so time travel keeps working; $snapshots reveals only the
#     total row count.
#   - Iceberg's table_changes table function, which returns changed rows.
#     Trino 484 authorizes a table function as ExecuteFunction, and as
#     CreateViewWithExecuteFunction for the owner of a view that calls it.
value_metadata_tables := {"files", "entries", "all_files", "all_entries", "partitions", "manifests", "all_manifests"}

side_door if {
	not core.trusted(identity)
	table := input.action.resource.table
	parts := split(table.tableName, "$")
	count(parts) == 2
	parts[1] in value_metadata_tables
	core.policied({"catalog": table.catalogName, "schema": table.schemaName, "name": parts[0]})
}

side_door if {
	not core.trusted(identity)
	input.action.operation in {"ExecuteFunction", "CreateViewWithExecuteFunction"}
	function := input.action.resource.function
	function.functionName == "table_changes"
	core.catalog_has_policies(function.catalogName)
}

# batch lists the indexes the identity may see. Visibility is the catalog
# guard's and the catalog manager's decision, so it is all of them or, without
# an active bundle, none. The indexes point into input.action.filterResources,
# except for FilterColumns: Trino sends one table per request and reads the
# indexes against that table's columns.
batch contains index if {
	core.allow(identity)
	input.action.operation != "FilterColumns"
	some index, resource in input.action.filterResources
	not rego_resource_denies(resource)
}

batch contains index if {
	core.allow(identity)
	input.action.operation == "FilterColumns"
	some index, column in input.action.filterResources[0].table.columns
	singleton := {"table": object.union(input.action.filterResources[0].table, {"columns": [column]})}
	not rego_resource_denies(singleton)
}

table_of(resource) := {
	"catalog": resource.catalogName,
	"schema": resource.schemaName,
	"name": resource.tableName,
}

valid_row_filters(raw) if {
	is_set(raw)
	every entry in raw {
		is_object(entry)
		is_string(entry.expression)
	}
}

valid_column_mask(raw) if {
	is_object(raw)
	is_string(raw.expression)
}

# row_filters is always defined (an empty set means no filter), so a missing
# rule can never be mistaken for "no filter" on a policied table.
row_filters contains {"expression": expression} if {
	expression := core.row_filter(identity, table_of(input.action.resource.table))
}

# A catalog's Rego answers from its package's rowFilters (ADR 0034). An answer
# of the wrong shape hides every row; an undefined rule is no filter.
row_filters contains {"expression": entry.expression} if {
	not core.trusted(identity)
	table := input.action.resource.table
	suffix := rego_package(table.catalogName)
	raw := data.catalogs[suffix].rowFilters
	valid_row_filters(raw)
	some entry in raw
}

row_filters contains {"expression": "false"} if {
	not core.trusted(identity)
	table := input.action.resource.table
	suffix := rego_package(table.catalogName)
	raw := data.catalogs[suffix].rowFilters
	not valid_row_filters(raw)
}

column_mask := {"expression": expression} if {
	column := input.action.resource.column
	expression := core.column_mask(identity, table_of(column), column.columnName)
}

column_mask := {"expression": raw.expression} if {
	not core.trusted(identity)
	column := input.action.resource.column
	suffix := rego_package(column.catalogName)
	raw := data.catalogs[suffix].columnMask
	valid_column_mask(raw)
}

column_mask := {"expression": "NULL"} if {
	not core.trusted(identity)
	column := input.action.resource.column
	suffix := rego_package(column.catalogName)
	raw := data.catalogs[suffix].columnMask
	not valid_column_mask(raw)
}

batch_column_masks contains {"index": index, "viewExpression": {"expression": expression}} if {
	some index, resource in input.action.filterResources
	expression := core.column_mask(identity, table_of(resource.column), resource.column.columnName)
}

batch_column_masks contains {"index": index, "viewExpression": {"expression": raw.expression}} if {
	not core.trusted(identity)
	some index, resource in input.action.filterResources
	suffix := rego_package(resource.column.catalogName)
	with_resource := object.union(input, {"action": object.union(input.action, {"resource": resource})})
	raw := data.catalogs[suffix].columnMask with input as with_resource
	valid_column_mask(raw)
}

batch_column_masks contains {"index": index, "viewExpression": {"expression": "NULL"}} if {
	not core.trusted(identity)
	some index, resource in input.action.filterResources
	suffix := rego_package(resource.column.catalogName)
	with_resource := object.union(input, {"action": object.union(input.action, {"resource": resource})})
	raw := data.catalogs[suffix].columnMask with input as with_resource
	not valid_column_mask(raw)
}
