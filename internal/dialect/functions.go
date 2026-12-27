package dialect

import "strings"

// TableFunction is a function used where a table is expected.
type TableFunction struct{ Name, Signature string }

// sqeTableFunctions are the table functions SQE 0.59.1 answers in every
// session. SHOW FUNCTIONS does not list them. The file readers are left out:
// they reach outside the catalogs (ADR 0032). So is unnest, which the SQE
// documentation lists and the server does not have.
var sqeTableFunctions = []TableFunction{
	{"generate_series", "generate_series(start, stop[, step])"},
	{"range", "range(start, stop[, step])"},
	{"table_files", "table_files(namespace, table[, catalog])"},
	{"table_history", "table_history(namespace, table[, catalog])"},
	{"table_manifests", "table_manifests(namespace, table[, catalog])"},
	{"table_partitions", "table_partitions(namespace, table[, catalog])"},
	{"table_refs", "table_refs(namespace, table[, catalog])"},
	{"table_snapshots", "table_snapshots(namespace, table[, catalog])"},
}

// noCall lists the SQL special forms the editor writes without parentheses.
var noCall = map[string]bool{
	"current_catalog": true, "current_date": true, "current_path": true,
	"current_role": true, "current_schema": true, "current_time": true,
	"current_timestamp": true, "current_user": true, "localtime": true,
	"localtimestamp": true, "session_user": true, "system_user": true,
	"user": true,
}

// Callable reports whether a function in the dialect takes parentheses; the
// special forms (current_date) do not. MySQL/MariaDB expose USER(),
// SESSION_USER() and SYSTEM_USER() as callable functions.
func Callable(dialectName, name string) bool {
	key := strings.ToLower(name)
	if !noCall[key] {
		return true
	}
	if (dialectName == MySQL || dialectName == MariaDB) &&
		(key == "user" || key == "session_user" || key == "system_user") {
		return true
	}
	return false
}
