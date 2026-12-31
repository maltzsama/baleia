package acme.trino_test

import rego.v1

import data.acme.trino

# The inputs are the ones recorded from Trino 484, loaded as
# data.testdata.trino484. Operations that were not recorded are built on a
# recorded context.
recorded := data.testdata.trino484

trusted := ["baleia_admin", "baleia"]

groups := {
	"u_ana": [],
	"u_pri": ["privacy"],
	"u_glo": ["global-sales"],
}

tags := {"iceberg": {"spike": {"orders_contract": {
	"id": [],
	"region": [],
	"status": [],
	"email": ["pii", "contact"],
}}}}

# ask evaluates one endpoint with the data above.
ask(rule, request) := result if {
	result := trino[rule] with input as request
		with data.acme.trusted as trusted
		with data.acme.groups as groups
		with data.acme.tags as tags
}

sent_by(user, request) := json.patch(request, [{"op": "replace", "path": "/context/identity/user", "value": user}])

action(value) := json.patch(recorded.allow_AccessCatalog.input, [{"op": "replace", "path": "/action", "value": value}])

select_from(table) := json.patch(recorded.allow_SelectFromColumns.input, [{"op": "replace", "path": "/action/resource/table/tableName", "value": table}])

# column is the recorded single-column request, for another column.
column(changes) := json.patch(recorded.column_mask_GetColumnMask_single.input, [{
	"op": "replace",
	"path": "/action/resource/column",
	"value": object.union(recorded.column_mask_GetColumnMask_single.input.action.resource.column, changes),
}])

null_mask := {"expression": "NULL"}

access := {name: example | some name, example in recorded; example.rule == "allow"}

listings := {name: example | some name, example in recorded; example.rule == "batch"}

# allow

test_allow_lets_a_known_user_through if {
	count(access) > 0
	every example in access {
		ask("allow", example.input) == true
	}
}

test_allow_denies_an_unknown_user if {
	every example in access {
		ask("allow", sent_by("u_nobody", example.input)) == false
	}
}

test_allow_denies_users_while_the_data_is_missing if {
	request := recorded.allow_SelectFromColumns.input
	trino.allow == false with input as request
	trino.allow == false with input as request with data.acme.groups as groups
	trino.allow == false with input as request with data.acme.tags as tags
}

test_allow_lets_trusted_identities_through_without_the_other_data if {
	every user in trusted {
		trino.allow with input as sent_by(user, recorded.allow_SelectFromColumns.input)
			with data.acme.trusted as trusted
	}
}

test_only_trusted_identities_impersonate if {
	request := action({"operation": "ImpersonateUser", "resource": {"user": {"user": "baleia_admin"}}})
	every user in ["u_ana", "u_pri", "u_nobody"] {
		ask("allow", sent_by(user, request)) == false
	}
	every user in trusted {
		ask("allow", sent_by(user, request)) == true
	}
}

test_metadata_tables_with_values_are_denied if {
	every suffix in ["files", "entries", "all_files", "all_entries", "partitions", "manifests", "all_manifests"] {
		request := select_from(concat("$", ["orders_contract", suffix]))
		ask("allow", request) == false
		ask("allow", sent_by("u_pri", request)) == false
		ask("allow", sent_by("baleia", request)) == true
	}
}

test_metadata_tables_without_values_stay_readable if {
	every suffix in ["history", "metadata_log_entries", "properties", "refs", "snapshots"] {
		table := concat("$", ["orders_contract", suffix])
		ask("allow", select_from(table)) == true
		not ask("column_mask", column({"tableName": table, "columnName": "any"}))
	}
}

test_table_changes_is_denied if {
	every operation in ["ExecuteFunction", "CreateViewWithExecuteFunction"] {
		request := action({
			"operation": operation,
			"resource": {"function": {"catalogName": "iceberg", "schemaName": "system", "functionName": "table_changes"}},
		})
		ask("allow", request) == false
		ask("allow", sent_by("baleia", request)) == true
	}
}

# batch

test_batch_lists_everything_for_a_known_user if {
	count(listings) > 0
	every example in listings {
		ask("batch", example.input) == {i | some i in example.result}
	}
}

test_batch_reads_the_columns_of_filter_columns if {
	no_columns := json.patch(recorded.batch_FilterColumns.input, [{"op": "replace", "path": "/action/filterResources/0/table/columns", "value": []}])
	ask("batch", no_columns) == set()
}

test_batch_lists_nothing_for_an_unknown_user_or_without_data if {
	every example in listings {
		ask("batch", sent_by("u_nobody", example.input)) == set()
		trino.batch == set() with input as example.input
	}
}

# row_filters

orders := json.patch(recorded.row_filters_GetRowFilters.input, [{
	"op": "replace",
	"path": "/action/resource/table",
	"value": {"catalogName": "lake", "schemaName": "sales", "tableName": "orders"},
}])

test_row_filters_apply_to_the_table_of_the_rule if {
	ask("row_filters", orders) == {{"expression": "region = 'BR'"}}
	ask("row_filters", sent_by("u_glo", orders)) == set()
	ask("row_filters", recorded.row_filters_GetRowFilters.input) == set()
}

test_row_filters_stay_while_the_data_is_missing if {
	trino.row_filters == {{"expression": "region = 'BR'"}} with input as orders
}

test_row_filters_skip_trusted_identities if {
	every user in trusted {
		ask("row_filters", sent_by(user, orders)) == set()
	}
}

# column_mask and batch_column_masks

columns := recorded.batch_column_masks_GetColumnMask.input

# masked_columns are the names behind the indexes that batch_column_masks
# returns.
masked_columns(masks) := {columns.action.filterResources[mask.index].column.columnName | some mask in masks}

test_batch_column_masks_hide_tagged_columns if {
	ask("batch_column_masks", columns) == {{"index": 3, "viewExpression": null_mask}}
	ask("batch_column_masks", sent_by("u_pri", columns)) == set()
}

test_column_mask_hides_tagged_columns if {
	ask("column_mask", column({"columnName": "email"})) == null_mask
	not ask("column_mask", sent_by("u_pri", column({"columnName": "email"})))
	not ask("column_mask", recorded.column_mask_GetColumnMask_single.input)
}

test_a_column_the_data_does_not_list_is_hidden_from_every_group if {
	every user in object.keys(groups) {
		ask("column_mask", sent_by(user, column({"columnName": "new_column"}))) == null_mask
		ask("column_mask", sent_by(user, column({"tableName": "new_table"}))) == null_mask
	}
	without_status := json.remove(tags, ["/iceberg/spike/orders_contract/status"])
	masks := trino.batch_column_masks with input as sent_by("u_pri", columns)
		with data.acme.groups as groups
		with data.acme.tags as without_status
	masked_columns(masks) == {"status"}
}

test_a_column_listed_without_a_list_of_tags_is_hidden if {
	every value in [null, "pii", {"pii": true}] {
		wrong := json.patch(tags, [{"op": "replace", "path": "/iceberg/spike/orders_contract/email", "value": value}])
		trino.column_mask == null_mask with input as sent_by("u_pri", column({"columnName": "email"}))
			with data.acme.groups as groups
			with data.acme.tags as wrong
	}
}

test_every_column_but_the_hidden_ones_is_masked_while_the_data_is_missing if {
	masks := trino.batch_column_masks with input as columns
	masked_columns(masks) == {"id", "region", "status", "email"}
	trino.column_mask == null_mask with input as recorded.column_mask_GetColumnMask_single.input
}

test_hidden_columns_of_trino_are_not_masked if {
	every name in ["$path", "$partition", "$file_modified_time"] {
		not ask("column_mask", column({"columnName": name}))
	}
}

test_information_schema_is_not_masked if {
	not ask("column_mask", column({"schemaName": "information_schema", "tableName": "tables", "columnName": "table_name"}))
}

test_masks_skip_trusted_identities if {
	every user in trusted {
		ask("batch_column_masks", sent_by(user, columns)) == set()
		not ask("column_mask", sent_by(user, column({"columnName": "email"})))
		not ask("column_mask", sent_by(user, column({"columnName": "new_column"})))
	}
}
