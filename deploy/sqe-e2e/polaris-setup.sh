#!/bin/sh
# The "lake" and "vault" catalogs, each on its own prefix of the rustfs bucket,
# with vended credentials: alice writes both, bob only reads "lake". Safe to run
# again.
set -eu
POLARIS=http://polaris:8181

until TOKEN=$(curl -sf -X POST "$POLARIS/api/catalog/v1/oauth/tokens" \
  -d 'grant_type=client_credentials&client_id=root&client_secret=sqe-e2e-polaris-secret&scope=PRINCIPAL_ROLE:ALL' |
  sed -n 's/.*"access_token":"\([^"]*\)".*/\1/p') && [ -n "$TOKEN" ]; do
  sleep 2
done

# 409 means it is already there.
api() { # method path body
  code=$(curl -s -o /tmp/answer -w '%{http_code}' -X "$1" "$POLARIS/api/management/v1$2" \
    -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d "$3")
  case "$code" in
    2* | 409) ;;
    *) echo "$1 $2: HTTP $code: $(cat /tmp/answer)" >&2; exit 1 ;;
  esac
}

principal() { # name principal-role
  api POST /principal-roles "{\"principalRole\":{\"name\":\"$2\"}}"
  api POST /principals "{\"principal\":{\"name\":\"$1\",\"type\":\"USER\"}}"
  api PUT "/principals/$1/principal-roles" "{\"principalRole\":{\"name\":\"$2\"}}"
}
# A role of the catalog with these privileges, given to a principal role.
role() { # catalog name principal-role privilege...
  catalog=$1 name=$2 principal_role=$3
  shift 3
  api POST "/catalogs/$catalog/catalog-roles" "{\"catalogRole\":{\"name\":\"$name\"}}"
  for privilege; do
    api PUT "/catalogs/$catalog/catalog-roles/$name/grants" "{\"grant\":{\"type\":\"catalog\",\"privilege\":\"$privilege\"}}"
  done
  api PUT "/principal-roles/$principal_role/catalog-roles/$catalog" "{\"catalogRole\":{\"name\":\"$name\"}}"
}

principal alice sqe_e2e_writer
principal bob sqe_e2e_reader
for catalog in lake vault; do
  api POST /catalogs "{\"catalog\":{\"name\":\"$catalog\",\"type\":\"INTERNAL\",
    \"properties\":{\"default-base-location\":\"s3://baleia/$catalog/\"},
    \"storageConfigInfo\":{\"storageType\":\"S3\",\"allowedLocations\":[\"s3://baleia/$catalog/\"],
      \"endpoint\":\"http://rustfs:9000\",\"endpointInternal\":\"http://rustfs:9000\",\"pathStyleAccess\":true}}}"
  role "$catalog" writer sqe_e2e_writer CATALOG_MANAGE_CONTENT
done
role lake reader sqe_e2e_reader CATALOG_READ_PROPERTIES NAMESPACE_LIST NAMESPACE_READ_PROPERTIES \
  TABLE_LIST TABLE_READ_PROPERTIES TABLE_READ_DATA VIEW_LIST VIEW_READ_PROPERTIES
# The connection's own account reads lake too: Trino types a data policy as it.
api PUT /principal-roles/service_admin/catalog-roles/lake '{"catalogRole":{"name":"writer"}}'
echo "catalogs lake and vault are ready"
