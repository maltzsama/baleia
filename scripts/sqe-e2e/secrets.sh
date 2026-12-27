#!/usr/bin/env bash
# Throwaway CA, server certificates, scope key and policy signing key, made at run time and kept
# only in Secrets of the e2e namespace.
set -euo pipefail

ns=baleia-sqe-e2e
kubectl=(kubectl --context "${K8S_PROFILE:-baleia}" -n "$ns")
dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT

if ! "${kubectl[@]}" get secret sqe-e2e-tls >/dev/null 2>&1; then
  openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj '/CN=sqe-e2e throwaway CA' \
    -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign' \
    -keyout "$dir/ca.key" -out "$dir/ca.crt" 2>/dev/null
  for name in keycloak sqe; do
    openssl req -newkey rsa:2048 -nodes -subj "/CN=$name" -keyout "$dir/$name.key" -out "$dir/$name.csr" 2>/dev/null
    openssl x509 -req -in "$dir/$name.csr" -CA "$dir/ca.crt" -CAkey "$dir/ca.key" -CAcreateserial -days 30 \
      -extfile <(printf 'subjectAltName=DNS:%s,DNS:%s.%s.svc\nextendedKeyUsage=serverAuth\nbasicConstraints=CA:FALSE' "$name" "$name" "$ns") \
      -out "$dir/$name.crt" 2>/dev/null
  done
  "${kubectl[@]}" create secret generic sqe-e2e-tls --from-file="$dir/ca.crt" \
    --from-file="$dir/keycloak.crt" --from-file="$dir/keycloak.key" \
    --from-file="$dir/sqe.crt" --from-file="$dir/sqe.key"
fi

if ! "${kubectl[@]}" get secret sqe-e2e-scope-key >/dev/null 2>&1; then
  openssl ecparam -name prime256v1 -genkey -noout -out "$dir/scope.pem"
  "${kubectl[@]}" create secret generic sqe-e2e-scope-key --from-file="$dir/scope.pem"
fi

if ! "${kubectl[@]}" get secret sqe-e2e-policy-key >/dev/null 2>&1; then
  openssl genrsa -out "$dir/policy.pem" 2048 2>/dev/null
  "${kubectl[@]}" create secret generic sqe-e2e-policy-key --from-file="$dir/policy.pem"
fi
