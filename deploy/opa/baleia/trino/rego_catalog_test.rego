package baleia.trino_test

import rego.v1

import data.baleia.trino

# A format_version 2 bundle with two catalogs that have hosted Rego (ADR 0034)
# and the same table name in each.
hosted_bundle := {
	"format_version": 2,
	"revision": "r1",
	"not_after": "2200-01-01T00:00:00Z",
	"subjects": {"u_ana": {"user": "u_ana", "teams": [], "groups": []}},
	"tables": {},
	"rego": {"lake": {"suffix": "lake", "allow": true}, "other": {"suffix": "other"}, "iceberg": {"suffix": "iceberg", "allow": true}},
}

hosted_catalogs := {
	"lake": {
		"rowFilters": {{"expression": "region = 'BR'"}},
		"columnMask": {"expression": "NULL"},
		"allow": true,
	},
	"other": {
		"rowFilters": {{"expression": "region = 'EU'"}},
	},
}

hosted_table_input(catalog, table) := {
	"context": {"identity": {"user": "u_ana"}},
	"action": {"resource": {"table": {"catalogName": catalog, "schemaName": "sales", "tableName": table}}},
}

hosted_column_input(catalog, table, column) := {
	"context": {"identity": {"user": "u_ana"}},
	"action": {"resource": {"column": {
		"catalogName": catalog,
		"schemaName": "sales",
		"tableName": table,
		"columnName": column,
	}}},
}

test_hosted_rego_answers_its_own_catalog if {
	trino.row_filters == {{"expression": "region = 'BR'"}} with input as hosted_table_input("lake", "orders")
		with data.baleia.bundle as hosted_bundle
		with data.baleia_deployment as deployment
		with data.catalogs as hosted_catalogs
}

test_hosted_rego_is_per_catalog_for_a_same_named_table if {
	trino.row_filters == {{"expression": "region = 'EU'"}} with input as hosted_table_input("other", "orders")
		with data.baleia.bundle as hosted_bundle
		with data.baleia_deployment as deployment
		with data.catalogs as hosted_catalogs
}

test_hosted_rego_column_mask if {
	trino.column_mask == {"expression": "NULL"} with input as hosted_column_input("lake", "orders", "email")
		with data.baleia.bundle as hosted_bundle
		with data.baleia_deployment as deployment
		with data.catalogs as hosted_catalogs
}

test_hosted_rego_wrong_shape_hides_rows_and_columns if {
	broken := {"lake": {"rowFilters": "oops", "columnMask": "oops"}}
	trino.row_filters == {{"expression": "false"}} with input as hosted_table_input("lake", "orders")
		with data.baleia.bundle as hosted_bundle
		with data.baleia_deployment as deployment
		with data.catalogs as broken
	trino.column_mask == {"expression": "NULL"} with input as hosted_column_input("lake", "orders", "email")
		with data.baleia.bundle as hosted_bundle
		with data.baleia_deployment as deployment
		with data.catalogs as broken
}

test_hosted_rego_allow_can_only_deny if {
	deny := {"lake": {"allow": false}}
	not trino.allow with input as hosted_table_input("lake", "orders")
		with data.baleia.bundle as hosted_bundle
		with data.baleia_deployment as deployment
		with data.catalogs as deny
	allowed := {"lake": {"allow": true, "rowFilters": {{"expression": "region = 'BR'"}}}}
	trino.allow with input as hosted_table_input("lake", "orders")
		with data.baleia.bundle as hosted_bundle
		with data.baleia_deployment as deployment
		with data.catalogs as allowed
}

test_trusted_identity_never_reaches_hosted_rego if {
	trusted := {"context": {"identity": {"user": "baleia"}}, "action": {"resource": {"table": {"catalogName": "lake", "schemaName": "sales", "tableName": "orders"}}}}
	trino.row_filters == set() with input as trusted
		with data.baleia.bundle as hosted_bundle
		with data.baleia_deployment as deployment
		with data.catalogs as hosted_catalogs
}

test_hosted_rego_undefined_allow_denies if {
	blocked := {"context": {"identity": {"user": "blocked"}}, "action": {"resource": {"table": {"catalogName": "iceberg", "schemaName": "sales", "tableName": "orders"}}}}
	not trino.allow with input as blocked
		with data.baleia.bundle as hosted_bundle
		with data.baleia_deployment as deployment
		with data.catalogs as hosted_catalogs
}

test_hosted_rego_batch_mask_gets_the_column_resource if {
	batch := {
		"context": {"identity": {"user": "u_ana"}},
		"action": {"operation": "GetColumnMask", "filterResources": [{"column": {
			"catalogName": "iceberg", "schemaName": "sales", "tableName": "orders", "columnName": "email",
		}}]},
	}
	trino.batch_column_masks == {{"index": 0, "viewExpression": {"expression": "NULL"}}} with input as batch
		with data.baleia.bundle as hosted_bundle
		with data.baleia_deployment as deployment
}

# A catalog session-property request names its catalog under
# catalogSessionProperty: the hosted policy answers for it, and a catalog whose
# allow is undefined denies it (ADR 0034), while a table request on a catalog
# whose allow is true stays allowed.
test_hosted_rego_catalog_session_property_is_consulted if {
	denied := {"context": {"identity": {"user": "u_ana"}}, "action": {"operation": "SetCatalogSessionProperty", "resource": {"catalogSessionProperty": {"catalogName": "iceberg"}}}}
	not trino.allow with input as denied
		with data.baleia.bundle as hosted_bundle
		with data.baleia_deployment as deployment
		with data.catalogs as hosted_catalogs
	allowed := {"context": {"identity": {"user": "u_ana"}}, "action": {"operation": "AccessCatalog", "resource": {"table": {"catalogName": "lake", "schemaName": "sales", "tableName": "orders"}}}}
	trino.allow with input as allowed
		with data.baleia.bundle as hosted_bundle
		with data.baleia_deployment as deployment
		with data.catalogs as hosted_catalogs
}

# FilterColumns asks the catalog's allow once per column: a hosted catalog whose
# allow is true keeps every column.
test_hosted_rego_filter_columns_asks_per_column if {
	filtercols := {
		"context": {"identity": {"user": "u_ana"}},
		"action": {"operation": "FilterColumns", "filterResources": [{"table": {
			"catalogName": "lake", "schemaName": "sales", "tableName": "orders", "columns": ["id", "email"],
		}}]},
	}
	trino.batch == {0, 1} with input as filtercols
		with data.baleia.bundle as hosted_bundle
		with data.baleia_deployment as deployment
		with data.catalogs as hosted_catalogs
}
