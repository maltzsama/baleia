#!/usr/bin/env bash
# Runs the SQE e2e suite (tests/sqe) on minikube, in the baleia-sqe-e2e
# namespace only, once for each setup: SQE alone, Trino and SQE on one Polaris
# catalog, the same with two SQE workers, SQE with a scope it does not apply,
# Trino alone, and the customer's own OPA (external). See README.md.
set -euo pipefail

cd "$(dirname "$0")/../.."
profile="${K8S_PROFILE:-baleia}"
ns=baleia-sqe-e2e
setups="${SQE_E2E_SETUPS:-sqe both workers union trino external}"
kubectl=(kubectl --context "$profile" -n "$ns")

for command in curl docker go helm kubectl minikube npx openssl; do
  command -v "$command" >/dev/null || { echo "sqe-e2e: required command is missing: $command" >&2; exit 1; }
done

[[ -x web/node_modules/.bin/playwright ]] || {
  echo "sqe-e2e: the browser tests are not installed: run npm ci and npm run e2e:install in web/" >&2
  exit 1
}

workdir="$(mktemp -d)"
forwards=()
stop_forwards() {
  if [[ ${#forwards[@]} -gt 0 ]]; then
    kill "${forwards[@]}" 2>/dev/null || true
    wait "${forwards[@]}" 2>/dev/null || true
    forwards=()
  fi
}

apply_stack() { # SQE's catalog scope mode
  kubectl kustomize --load-restrictor LoadRestrictionsNone deploy/sqe-e2e |
    sed "s/^\( *\)mode = \"binding\"/\1mode = \"$1\"/" | kubectl --context "$profile" apply -f -
}
# Set while SQE runs in union mode, so that a failed run does not leave it.
union=""
# SQE goes on computing a cancelled query (ADR 0032), so it restarts after a
# run of the tests, also a failed one.
sqe_used=""
restart_sqe() {
  [[ -n "$union$sqe_used" ]] || return 0
  [[ -z "$union" ]] || apply_stack binding
  union=""
  sqe_used=""
  "${kubectl[@]}" rollout restart deployment/sqe
}
trap 'stop_forwards; restart_sqe || true; rm -rf "$workdir"' EXIT

echo "sqe-e2e: building the images in the minikube node"
(
  eval "$(minikube -p "$profile" docker-env --shell bash)"
  docker build --network=host -t baleia:sqe-e2e .
  docker build --network=host -t baleia-sqe:0.59.1 -f deploy/sqe-e2e/sqe.Dockerfile deploy/sqe-e2e
)
plugin_version="${BALEIA_PLUGIN_VERSION:-$(sed -n 's/^BALEIA_PLUGIN_VERSION *?*= *//p' Makefile)}"
if ! minikube -p "$profile" image ls | grep -q "baleia-plugins:$plugin_version\$"; then
  make k8s-plugin-bundle K8S_PROFILE="$profile"
fi

echo "sqe-e2e: starting the stack"
kubectl --context "$profile" apply -f deploy/sqe-e2e/namespace.yaml
K8S_PROFILE="$profile" scripts/sqe-e2e/secrets.sh
# Polaris keeps its catalog in memory: the job that makes it runs every time.
"${kubectl[@]}" delete job polaris-setup --ignore-not-found
apply_stack binding
"${kubectl[@]}" rollout status statefulset/postgres --timeout=5m
for deployment in rustfs keycloak polaris temporal; do
  "${kubectl[@]}" rollout status "deployment/$deployment" --timeout=5m
done
"${kubectl[@]}" wait --for=condition=complete job/rustfs-bucket-init job/polaris-setup --timeout=5m

"${kubectl[@]}" get secret sqe-e2e-tls -o jsonpath='{.data.ca\.crt}' | base64 -d >"$workdir/ca.crt"
"${kubectl[@]}" get secret sqe-e2e-scope-key -o jsonpath='{.data.scope\.pem}' | base64 -d >"$workdir/scope.pem"
"${kubectl[@]}" get secret sqe-e2e-policy-key -o jsonpath='{.data.policy\.pem}' | base64 -d >"$workdir/policy.pem"
openssl rsa -in "$workdir/policy.pem" -pubout -out "$workdir/policy.pub" 2>/dev/null

forward() { # service local-port remote-port
  "${kubectl[@]}" port-forward "svc/$1" "$2:$3" >"$workdir/forward-$1.log" 2>&1 &
  forwards+=("$!")
  for _ in $(seq 1 50); do
    grep -q 'Forwarding from' "$workdir/forward-$1.log" && return
    kill -0 "${forwards[-1]}" 2>/dev/null || break
    sleep 0.2
  done
  echo "sqe-e2e: cannot forward port $2 to $1: $(cat "$workdir/forward-$1.log")" >&2
  exit 1
}

for setup in $setups; do
  echo "sqe-e2e: setup $setup"
  args=()
  sqe_replicas=1
  if [[ "$setup" == trino ]]; then
    sqe_replicas=0
    args+=(--set-string config.BALEIA_SQE_ENABLED=false)
  else
    args+=(--set-string config.BALEIA_SQE_ENABLED=true
      --set-file "secrets.values.BALEIA_SQE_SCOPE_KEY=$workdir/scope.pem")
  fi
  if [[ "$setup" == both || "$setup" == workers || "$setup" == trino || "$setup" == external ]]; then
    args+=(--set trino.enabled=true
      --set "trino.plugin.version=$plugin_version"
      --set "trino.plugin.image=baleia-plugins:$plugin_version"
      --set-string "config.BALEIA_PLUGIN_VERSION=$plugin_version"
      --set trino.jvmHeap=2G
      --set trino.resources.requests.memory=2Gi
      --set trino.resources.limits.memory=4Gi)
  fi
  if [[ "$setup" == both || "$setup" == workers ]]; then
    # OPA runs beside Trino and filters what it reads. It polls fast, so that a
    # publish shows within seconds.
    args+=(--set trino.dataPolicies.enabled=true
      --set trino.dataPolicies.persistence.enabled=false
      --set trino.dataPolicies.opa.polling.minDelaySeconds=1
      --set trino.dataPolicies.opa.polling.maxDelaySeconds=3
      --set-file "trino.dataPolicies.publicKey=$workdir/policy.pub"
      --set-string secrets.values.BALEIA_OPA_TOKEN=sqe-e2e-opa-token-not-for-production
      --set-file "secrets.values.BALEIA_DATA_POLICY_SIGNING_KEY=$workdir/policy.pem")
  fi
  if [[ "$setup" == external ]]; then
    # The customer's own OPA governs: Baleia's policies are read-only and every
    # catalog is withheld from engines that do not ask it (ADR 0033).
    args+=(--set-string config.BALEIA_DATA_POLICIES=external)
  fi
  "${kubectl[@]}" scale deployment/sqe --replicas="$sqe_replicas"
  # A worker secret is what makes the coordinator take workers.
  workers=0
  if [[ "$setup" == workers ]]; then
    workers=2
    "${kubectl[@]}" set env deployment/sqe --from=secret/sqe-e2e-worker-secret --prefix=SQE_COORDINATOR__
  else
    "${kubectl[@]}" set env deployment/sqe SQE_COORDINATOR__WORKER_SECRET-
  fi
  "${kubectl[@]}" scale statefulset/sqe-worker --replicas="$workers"
  if [[ "$setup" == union ]]; then
    union=yes
    apply_stack union
    "${kubectl[@]}" rollout restart deployment/sqe
  fi
  helm upgrade --install baleia deploy/helm/baleia --kube-context "$profile" -n "$ns" \
    -f deploy/sqe-e2e/values.yaml "${args[@]}" --wait --wait-for-jobs --timeout 10m
  # The image tag does not change when the image does.
  "${kubectl[@]}" rollout restart deployment/baleia-api deployment/baleia-worker
  for deployment in baleia-api baleia-worker; do
    "${kubectl[@]}" rollout status "deployment/$deployment" --timeout=5m
  done
  # A pass of SQE's readiness also shows it reaches Polaris.
  [[ "$sqe_replicas" == 0 ]] || "${kubectl[@]}" rollout status deployment/sqe --timeout=5m
  [[ "$workers" == 0 ]] || "${kubectl[@]}" rollout status statefulset/sqe-worker --timeout=5m

  forward baleia-api 18080 8080
  forward keycloak 18443 8443
  [[ "$sqe_replicas" == 0 ]] || forward sqe 19090 9090
  ready=""
  for _ in $(seq 1 60); do
    curl -fsS --max-time 2 http://localhost:18080/readyz >/dev/null 2>&1 && { ready=yes; break; }
    sleep 1
  done
  [[ -n "$ready" ]] || { echo "sqe-e2e: the API is not ready: $(cat "$workdir/forward-baleia-api.log")" >&2; exit 1; }

  [[ "$sqe_replicas" == 0 ]] || sqe_used=yes
  SQE_E2E_SETUP="$setup" \
    SQE_E2E_CA_FILE="$workdir/ca.crt" \
    SQE_E2E_KEYCLOAK_ADDR=127.0.0.1:18443 \
    SQE_E2E_METRICS_ADDR=127.0.0.1:19090 \
    SQE_E2E_KUBE_CONTEXT="$profile" \
    go test -tags sqee2e -count=1 -timeout 20m -v ./tests/sqe
  # The browser tests use the tables that the suite left.
  if [[ "$setup" == sqe || "$setup" == both ]]; then
    (cd web && SQE_E2E_SETUP="$setup" npx playwright test --config playwright.sqe.config.ts)
  fi
  stop_forwards
  restart_sqe
done
echo "sqe-e2e: every setup passed: $setups"
