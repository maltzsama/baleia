#!/bin/sh
# The "lake" catalog on the rustfs bucket, with vended credentials, and what
# alice may do in it. Safe to run again.
set -eu
POLARIS=http://polaris:8181
CATALOG=lake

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

api POST /catalogs "{\"catalog\":{\"name\":\"$CATALOG\",\"type\":\"INTERNAL\",
  \"properties\":{\"default-base-location\":\"s3://baleia/$CATALOG/\"},
  \"storageConfigInfo\":{\"storageType\":\"S3\",\"allowedLocations\":[\"s3://baleia/$CATALOG/\"],
    \"endpoint\":\"http://rustfs:9000\",\"endpointInternal\":\"http://rustfs:9000\",\"pathStyleAccess\":true}}}"
api POST "/catalogs/$CATALOG/catalog-roles" '{"catalogRole":{"name":"writer"}}'
api PUT "/catalogs/$CATALOG/catalog-roles/writer/grants" '{"grant":{"type":"catalog","privilege":"CATALOG_MANAGE_CONTENT"}}'
api POST /principal-roles '{"principalRole":{"name":"sqe_e2e_writer"}}'
api PUT "/principal-roles/sqe_e2e_writer/catalog-roles/$CATALOG" '{"catalogRole":{"name":"writer"}}'
api POST /principals '{"principal":{"name":"alice","type":"USER"}}'
api PUT /principals/alice/principal-roles '{"principalRole":{"name":"sqe_e2e_writer"}}'
echo "catalog $CATALOG is ready"
