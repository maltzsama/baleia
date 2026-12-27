#!/usr/bin/env bash
# Throwaway CA, server certificates, scope key, policy signing key and worker secret, made at run
# time and kept only in Secrets of the e2e namespace.
set -euo pipefail

ns=baleia-sqe-e2e
kubectl=(kubectl --context "${K8S_PROFILE:-baleia}" -n "$ns")
dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT

if ! "${kubectl[@]}" get secret sqe-e2e-tls >/dev/null 2>&1; then
  openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj '/CN=sqe-e2e throwaway CA' \
    -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign' \
    -keyout "$dir/ca.key" -out "$dir/ca.crt" 2>/dev/null
  # The workers are two pods of one certificate, each dialled by its own name.
  workers=',DNS:sqe-worker-0.sqe-worker,DNS:sqe-worker-1.sqe-worker'
  for name in keycloak sqe sqe-worker; do
    extra=''
    [[ "$name" != sqe-worker ]] || extra="$workers"
    openssl req -newkey rsa:2048 -nodes -subj "/CN=$name" -keyout "$dir/$name.key" -out "$dir/$name.csr" 2>/dev/null
    openssl x509 -req -in "$dir/$name.csr" -CA "$dir/ca.crt" -CAkey "$dir/ca.key" -CAcreateserial -days 30 \
      -extfile <(printf 'subjectAltName=DNS:%s,DNS:%s.%s.svc%s\nextendedKeyUsage=serverAuth\nbasicConstraints=CA:FALSE' "$name" "$name" "$ns" "$extra") \
      -out "$dir/$name.crt" 2>/dev/null
  done
  "${kubectl[@]}" create secret generic sqe-e2e-tls --from-file="$dir/ca.crt" \
    --from-file="$dir/keycloak.crt" --from-file="$dir/keycloak.key" \
    --from-file="$dir/sqe.crt" --from-file="$dir/sqe.key" \
    --from-file="$dir/sqe-worker.crt" --from-file="$dir/sqe-worker.key"
fi

# What the coordinator and the workers authenticate each other with.
if ! "${kubectl[@]}" get secret sqe-e2e-worker-secret >/dev/null 2>&1; then
  openssl rand -hex 32 | tr -d '\n' >"$dir/WORKER_SECRET"
  "${kubectl[@]}" create secret generic sqe-e2e-worker-secret --from-file="$dir/WORKER_SECRET"
fi

if ! "${kubectl[@]}" get secret sqe-e2e-scope-key >/dev/null 2>&1; then
  openssl ecparam -name prime256v1 -genkey -noout -out "$dir/scope.pem"
  "${kubectl[@]}" create secret generic sqe-e2e-scope-key --from-file="$dir/scope.pem"
fi

if ! "${kubectl[@]}" get secret sqe-e2e-policy-key >/dev/null 2>&1; then
  openssl genrsa -out "$dir/policy.pem" 2048 2>/dev/null
  "${kubectl[@]}" create secret generic sqe-e2e-policy-key --from-file="$dir/policy.pem"
fi
