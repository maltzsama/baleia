#!/usr/bin/env bash
# Removes what make e2e-sqe installed, object by object, and keeps the
# namespace and the images.
set -euo pipefail

cd "$(dirname "$0")/../.."
profile="${K8S_PROFILE:-baleia}"
ns=baleia-sqe-e2e

helm uninstall baleia --kube-context "$profile" -n "$ns" --ignore-not-found --wait
kubectl kustomize --load-restrictor LoadRestrictionsNone deploy/sqe-e2e |
  awk '/^---$/ { if (doc !~ /\nkind: Namespace\n/) printf "%s---\n", doc; doc = "\n"; next }
    { doc = doc $0 "\n" }
    END { if (doc !~ /\nkind: Namespace\n/) printf "%s", doc }' |
  kubectl --context "$profile" delete --ignore-not-found -f -
kubectl --context "$profile" -n "$ns" delete secret sqe-e2e-tls sqe-e2e-scope-key sqe-e2e-policy-key sqe-e2e-worker-secret --ignore-not-found
kubectl --context "$profile" -n "$ns" delete pvc --all
