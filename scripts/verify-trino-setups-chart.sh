#!/usr/bin/env bash
# Chart test for #1425: the three engine setups. Trino in the chart and an
# external Trino keep their wiring; with no Trino the API, worker and migration
# get an empty TRINO_URL (the binary reads an unset one as localhost) and no
# other Trino setting, and settings that need a Trino fail the render.
# Rendering with `helm template` needs no cluster.
set -euo pipefail

chart="${1:-deploy/helm/baleia}"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

existing=(--set existingSecret=x)
# Every Trino credential is given, to prove that none of them is rendered
# without a Trino.
created=(
  --set secrets.create=true
  --set secrets.values.JWT_SECRET=abcdef0123456789abcdef
  --set secrets.values.BALEIA_ENCRYPTION_KEY=fedcba9876543210fedcba9876543210
  --set secrets.values.DATABASE_URL=postgresql://b
  --set secrets.values.BALEIA_TRINO_PASSWORD=trino-password
  --set secrets.values.BALEIA_TRINO_DB_PASSWORD=registry-password
  --set secrets.values.BALEIA_TRINO_EVENTS_TOKEN=abcdefabcdefabcdefabcdefabcdefab
  --set secrets.values.BALEIA_DATA_POLICY_SIGNING_KEY=dummy
  --set secrets.values.BALEIA_OPA_TOKEN=abcdef0123456789abcdef
)
none=(--set biGateway.enabled=false)

render() {
  helm template baleia "$chart" "$@"
}

# grep reads the whole stream (no -q): with pipefail, an early exit would turn
# the producer's SIGPIPE into a failure.
expect() {
  local manifest="$1" pattern="$2" label="$3"
  printf '%s\n' "$manifest" | grep -- "$pattern" >/dev/null || fail "$label"
}

# The manifest of one template.
part() {
  printf '%s\n' "$1" | awk -v file="/templates/$2" '
    /^# Source: / { on = index($0, file) > 0; next }
    on'
}

# Every configMapKeyRef on the Baleia ConfigMap names a key it renders: the pod
# would otherwise stay in CreateContainerConfigError.
check_refs() {
  local manifest="$1" label="$2" keys refs key
  keys="$(part "$manifest" configmap.yaml | sed -n '/^data:/,$s/^  \([A-Za-z0-9_.-]*\):.*/\1/p')"
  refs="$(printf '%s\n' "$manifest" | awk '
    /configMapKeyRef:/ { ref = 1; next }
    ref && $1 == "key:" { print $2; ref = 0 }' | sort -u)"
  [ -n "$keys" ] && [ -n "$refs" ] || fail "$label: found no ConfigMap keys or references"
  for key in $refs; do
    printf '%s\n' "$keys" | grep -Fx -- "$key" >/dev/null || fail "$label: $key is referenced but not in the ConfigMap"
  done
}

check_trino_url_refs() {
  local manifest="$1" label="$2" file
  for file in deployment-api.yaml deployment-worker.yaml job-migrate.yaml; do
    [ "$(part "$manifest" "$file" | grep -c 'name: TRINO_URL$')" -eq 1 ] \
      || fail "$label: $file must set TRINO_URL exactly once"
  done
}

# 1) Trino in the chart.
for secrets in existing created; do
  declare -n args="$secrets"
  label="in-chart Trino ($secrets secret)"
  m="$(render "${args[@]}" --set trino.enabled=true --set trino.plugin.version=0.11.0)" \
    || fail "$label did not render"
  expect "$m" 'TRINO_URL: "https://baleia-trino\.' "$label: TRINO_URL is not the in-chart service"
  expect "$m" 'name: BALEIA_TRINO_PASSWORD' "$label: no Trino password"
  expect "$m" 'name: BALEIA_TRINO_CA_FILE' "$label: no in-chart CA"
  expect "$m" 'BALEIA_BI_GATEWAY_ADDR' "$label: no BI gateway"
  # The wait for the registry asks the host that the catalog store reads.
  expect "$m" '@postgres:5432/baleia' "$label: the registry wait is not on the release's Postgres"
  check_trino_url_refs "$m" "$label"
  check_refs "$m" "$label"
done

# 2) An external Trino.
for secrets in existing created; do
  declare -n args="$secrets"
  label="external Trino ($secrets secret)"
  m="$(render "${args[@]}" --set config.TRINO_URL=https://trino.example.com:8443)" \
    || fail "$label did not render"
  expect "$m" 'TRINO_URL: "https://trino.example.com:8443"' "$label: TRINO_URL is not the external one"
  expect "$m" 'name: BALEIA_TRINO_PASSWORD' "$label: no Trino password"
  expect "$m" 'BALEIA_TRINO_ADMIN_USER: "baleia_admin"' "$label: no Trino admin user"
  expect "$m" 'BALEIA_BI_GATEWAY_ADDR' "$label: no BI gateway"
  check_trino_url_refs "$m" "$label"
  check_refs "$m" "$label"
done

# 3) No Trino: an empty, or removed, config.TRINO_URL.
# Only TRINO_URL may mention Trino: its ConfigMap entry, env name and key.
check_none() {
  local label="$1" m other
  shift
  m="$(render "${none[@]}" "$@")" || fail "$label did not render"
  expect "$m" '^  TRINO_URL: ""$' "$label: the ConfigMap does not render an empty TRINO_URL"
  check_trino_url_refs "$m" "$label"
  check_refs "$m" "$label"
  other="$(printf '%s\n' "$m" | grep -v '^ *#' | grep -i trino \
    | grep -Ev '^ *(TRINO_URL: ""|- name: TRINO_URL|key: TRINO_URL)$' || true)"
  [ -z "$other" ] || fail "$label renders Trino settings:
$other"
  if printf '%s\n' "$m" | grep -E 'BALEIA_(OPA_TOKEN|DATA_POLICY_SIGNING_KEY|DEFAULT_ENGINE_ID)' >/dev/null; then
    fail "$label renders data policy settings"
  fi
}

for secrets in existing created; do
  declare -n args="$secrets"
  check_none "no Trino ($secrets secret)" "${args[@]}"
  check_none "no Trino, TRINO_URL=null ($secrets secret)" "${args[@]}" --set config.TRINO_URL=null
done
# Trino settings left in config are dropped too.
check_none "no Trino with leftover Trino config" "${existing[@]}" \
  --set config.BALEIA_TRINO_ADMIN_USER=admin \
  --set config.BALEIA_TRINO_SERVICE_USER=service \
  --set config.BALEIA_TRINO_CA_FILE=/etc/ca.crt \
  --set config.BALEIA_TRINO_PASSWORD=@baleia-secret:env:P \
  --set config.BALEIA_TRINO_DB_PASSWORD=@baleia-secret:env:D \
  --set config.BALEIA_TRINO_EVENTS_TOKEN=@baleia-secret:env:T \
  --set config.BALEIA_PLUGIN_VERSION=0.11.0

# A signing key referenced from config is passed through, and still resolves.
m="$(render "${existing[@]}" "${none[@]}" \
  --set config.BALEIA_DATA_POLICY_SIGNING_KEY=@baleia-secret:env:K)" \
  || fail "no Trino with a signing key reference did not render"
check_refs "$m" "no Trino with a signing key reference"

# 4) Settings that need a Trino fail the render and say how to get out.
expect_fail() {
  local setting="$1" secrets out
  shift
  for secrets in existing created; do
    local -n args="$secrets"
    if out="$(render "${args[@]}" "$@" 2>&1)"; then
      fail "$setting without a Trino was accepted ($secrets secret)"
    fi
    expect "$out" "$setting.* needs a Trino" "the failure does not name $setting: $out"
    expect "$out" 'trino.enabled=true' "the $setting failure does not offer the in-chart Trino"
    expect "$out" 'config.TRINO_URL' "the $setting failure does not offer an external Trino"
  done
}

expect_fail biGateway.enabled
expect_fail trino.dataPolicies.enabled "${none[@]}" --set trino.dataPolicies.enabled=true
expect_fail config.BALEIA_DATA_POLICIES "${none[@]}" --set config.BALEIA_DATA_POLICIES=opa
expect_fail trino.queryEvents.enabled "${none[@]}" --set trino.queryEvents.enabled=true

echo "ok: the chart renders Trino in the chart, an external Trino and none"
