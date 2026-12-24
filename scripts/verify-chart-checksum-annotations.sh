#!/usr/bin/env bash
# Chart test for #1395: a `checksum/*` pod annotation is a hash, and a hash that
# reads as a YAML number (all digits, or digits with one `e`) renders as a number
# when unquoted, so the API server refuses the Deployment. Render the chart in
# every configuration that sets one and fail on any value that is not quoted.
# Rendering with `helm template` needs no cluster.
set -euo pipefail

chart="${1:-deploy/helm/baleia}"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
openssl genrsa -out "$work/key.pem" 2048 2>/dev/null
openssl rsa -in "$work/key.pem" -pubout -out "$work/key.pub" 2>/dev/null
openssl ecparam -name prime256v1 -genkey -noout -out "$work/sqe.pem"

secrets=(
  --set secrets.create=true
  --set secrets.values.JWT_SECRET=abcdef0123456789abcdef
  --set secrets.values.BALEIA_ENCRYPTION_KEY=fedcba9876543210fedcba9876543210
  --set secrets.values.DATABASE_URL=postgresql://b
  --set secrets.values.BALEIA_TRINO_PASSWORD=trino-password
  --set-file secrets.values.BALEIA_DATA_POLICY_SIGNING_KEY="$work/key.pem"
  --set-file trino.dataPolicies.publicKey="$work/key.pub"
  --set-file secrets.values.BALEIA_SQE_SCOPE_KEY="$work/sqe.pem"
)

seen=0
check() {
  local name="$1"
  shift
  local out
  out="$(helm template baleia "$chart" "$@")"
  local found
  found="$(printf '%s\n' "$out" | grep -c 'checksum/[^:]*:' || true)"
  seen=$((seen + found))
  if printf '%s\n' "$out" | grep -n 'checksum/[^:]*: *[^" ]' >&2; then
    fail "$name: a checksum annotation is not a quoted string"
  fi
}

check "external Trino" "${secrets[@]}" --set config.TRINO_URL=http://trino.example.com:8080
check "dev values" -f deploy/dev/values-dev.yaml "${secrets[@]}"
check "trino" "${secrets[@]}" --set trino.enabled=true --set trino.plugin.version=0.11.0
check "trino with data policies" "${secrets[@]}" \
  --set trino.enabled=true --set trino.plugin.version=0.11.0 \
  --set trino.dataPolicies.enabled=true

[ "$seen" -gt 0 ] || fail "no checksum annotation rendered; the check covers nothing"
echo "ok: $seen checksum annotations, all quoted"
