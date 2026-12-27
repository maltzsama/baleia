#!/usr/bin/env bash
# Chart test for the SQE scope keys (ADR 0032, #1433): the API and worker read
# them from the Secret, nothing about SQE is rendered without a key, a key never
# reaches the ConfigMap, and changing one rolls the pods.
# Rendering with `helm template` needs no cluster.
set -euo pipefail

chart="${1:-deploy/helm/baleia}"
primary=BALEIA_SQE_SCOPE_KEY
secondary=BALEIA_SQE_SCOPE_KEY_SECONDARY

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
for key in one two three; do
  openssl ecparam -name prime256v1 -genkey -noout -out "$work/$key.pem"
done

# No Trino: the keys do not depend on one.
created=(
  --set biGateway.enabled=false
  --set secrets.create=true
  --set secrets.values.JWT_SECRET=abcdef0123456789abcdef
  --set secrets.values.BALEIA_ENCRYPTION_KEY=fedcba9876543210fedcba9876543210
  --set secrets.values.DATABASE_URL=postgresql://b
)
existing=(--set biGateway.enabled=false --set existingSecret=x)
one=(--set-file "secrets.values.$primary=$work/one.pem")
two=("${one[@]}" --set-file "secrets.values.$secondary=$work/two.pem")

render() {
  helm template baleia "$chart" "$@"
}

# The manifest of one template.
part() {
  printf '%s\n' "$1" | awk -v file="/templates/$2" '
    /^# Source: / { on = index($0, file) > 0; next }
    on'
}

# How many lines match. grep reads the whole stream, so pipefail sees no SIGPIPE.
count() {
  printf '%s\n' "$1" | grep -cE -- "$2" || true
}

# Fail unless both Deployments set the variable once, from the given Secret.
from_secret() {
  local manifest="$1" key="$2" secret="$3" file dep
  for file in deployment-api.yaml deployment-worker.yaml; do
    dep="$(part "$manifest" "$file")"
    [ "$(count "$dep" "name: $key\$")" -eq 1 ] || fail "$file does not set $key once"
    [ "$(count "$dep" "secretKeyRef: \{ name: $secret, key: $key, optional: true \}")" -eq 1 ] \
      || fail "$file does not read $key from the Secret $secret"
  done
}

# The Secret's value, decoded from its quoted string, is the key file.
in_secret() {
  local value
  value="$(part "$1" secret.yaml | sed -n "s/^  $2: //p")"
  [ -n "$value" ] || fail "the Secret has no $2"
  printf '%s' "$value" | jq -j . | cmp -s - "$work/$3.pem" || fail "the Secret's $2 is not the key in $3.pem"
}

# The annotation of both Deployments, which must be one quoted hash.
checksum() {
  local lines
  lines="$(printf '%s\n' "$1" | grep -E 'checksum/sqe-scope-keys: "[0-9a-f]{64}"$' || true)"
  [ "$(count "$lines" checksum)" -eq 2 ] || fail "the API and worker need a quoted checksum of the SQE keys"
  printf '%s\n' "$lines" | sort -u
}

m="$(render "${created[@]}")"
[ "$(count "$m" '[Ss][Qq][Ee]')" -eq 0 ] || fail "something about SQE is rendered without a key"

m="$(render "${created[@]}" "${one[@]}")"
in_secret "$m" "$primary" one
from_secret "$m" "$primary" baleia-secret
[ "$(count "$m" "$secondary")" -eq 0 ] || fail "the secondary is rendered without being set"
sum_one="$(checksum "$m")"

m="$(render "${created[@]}" "${two[@]}")"
in_secret "$m" "$primary" one
in_secret "$m" "$secondary" two
from_secret "$m" "$primary" baleia-secret
from_secret "$m" "$secondary" baleia-secret
sum_two="$(checksum "$m")"
[ "$sum_two" != "$sum_one" ] || fail "adding the secondary does not change the checksum"
sum="$(checksum "$(render "${created[@]}" "${two[@]}" --set-file "secrets.values.$primary=$work/three.pem")")"
[ "$sum" != "$sum_two" ] || fail "a new primary does not change the checksum"
sum="$(checksum "$(render "${created[@]}" "${two[@]}" --set-file "secrets.values.$secondary=$work/three.pem")")"
[ "$sum" != "$sum_two" ] || fail "a new secondary does not change the checksum"

# The chart cannot see the keys of an existing Secret: both optional, no checksum.
m="$(render "${existing[@]}")"
from_secret "$m" "$primary" x
from_secret "$m" "$secondary" x
[ "$(count "$m" 'checksum/sqe')" -eq 0 ] || fail "existingSecret renders an SQE checksum"

# A reference in config replaces the Secret entry and reference of that key only.
m="$(render "${created[@]}" "${two[@]}" --set "config.$primary=@baleia-secret[file:sqe]")"
in_secret "$m" "$secondary" two
from_secret "$m" "$secondary" baleia-secret
[ "$(count "$(part "$m" secret.yaml)" "$primary:")" -eq 0 ] || fail "the Secret holds a key that config names"
[ "$(count "$m" "secretKeyRef: .*key: $primary,")" -eq 0 ] || fail "a key that config names is also read from the Secret"
for file in deployment-api.yaml deployment-worker.yaml; do
  [ "$(count "$(part "$m" "$file")" "name: $primary\$")" -eq 1 ] || fail "$file does not set $primary from config"
done
m="$(render "${existing[@]}" --set "config.$secondary=@baleia-secret[file:sqe]")"
from_secret "$m" "$primary" x
[ "$(count "$m" "secretKeyRef: .*key: $secondary,")" -eq 0 ] || fail "a secondary that config names is also read from the Secret"

# A PEM under config would be published in the ConfigMap, and in the error.
body="$(sed -n 2p "$work/one.pem")"
for key in "$primary" "$secondary"; do
  if out="$(render "${existing[@]}" --set-file "config.$key=$work/one.pem" 2>&1)"; then
    fail "a PEM key in config.$key was accepted"
  fi
  [ "$(count "$out" "config\.$key holds a PEM key")" -eq 1 ] || fail "unclear failure for config.$key: $out"
  [[ "$out" != *"$body"* ]] || fail "the failure for config.$key repeats the key"
done

refuses_secondary() {
  local name="$1" out
  shift
  if out="$(render "${created[@]}" "$@" 2>&1)"; then
    fail "$name: a secondary without a primary was accepted"
  fi
  [ "$(count "$out" "$secondary needs $primary")" -eq 1 ] || fail "$name: unclear failure: $out"
}
refuses_secondary "secondary alone" --set-file "secrets.values.$secondary=$work/two.pem"
refuses_secondary "secondary named in config" --set "config.$secondary=@baleia-secret[file:sqe]"
# config wins over secrets.values, so an empty value there unsets the primary.
refuses_secondary "primary emptied in config" "${two[@]}" --set-string "config.$primary="

# SQE turned on: a chart that creates the Secret needs the key, from the values
# or a reference; of an existing Secret it cannot tell.
enabled=(--set-string config.BALEIA_SQE_ENABLED=true)
if out="$(render "${created[@]}" "${enabled[@]}" 2>&1)"; then
  fail "SQE was enabled without a key"
fi
[ "$(count "$out" "config\.BALEIA_SQE_ENABLED needs $primary")" -eq 1 ] || fail "unclear failure without a key: $out"
render "${created[@]}" --set-string config.BALEIA_SQE_ENABLED=false >/dev/null
render "${created[@]}" "${enabled[@]}" "${one[@]}" >/dev/null
render "${created[@]}" "${enabled[@]}" --set "config.$primary=@baleia-secret[file:sqe]" >/dev/null
render "${existing[@]}" "${enabled[@]}" >/dev/null

echo "ok: the SQE scope keys reach the API and worker through the Secret only"
