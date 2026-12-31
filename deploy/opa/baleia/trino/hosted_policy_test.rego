package catalogs.iceberg

import rego.v1

allow if input.context.identity.user != "blocked"

rowFilters contains {"expression": "region = 'BR'"} if {
	input.action.operation == "GetRowFilters"
}

columnMask := {"expression": "NULL"} if {
	input.action.resource.column.columnName == "email"
}
