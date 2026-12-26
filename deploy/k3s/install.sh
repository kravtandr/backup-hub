#!/usr/bin/env bash
# Install once in a new namespace on an explicitly selected cluster.
set -euo pipefail
cd "$(dirname "$0")/../.."
if [[ $# -ne 2 || -z $1 || -z $2 ]]; then
    echo "Usage: bash deploy/k3s/install.sh CONTEXT NEW_NAMESPACE" >&2
    exit 2
fi
context=$1
namespace=$2
dir=${BH_DIR:-"$PWD/.runtime/k3s"}/install
hub_files=(hub/{hub.json,ca.pem,identity.key,identity.pem})
worker_files=(worker/{worker.json,ca.pem,identity.key,identity.pem,repo.secret})
for file in "${hub_files[@]}" "${worker_files[@]}" files/proof.txt vault/repo/config; do
    if [[ ! -s "$dir/$file" || -L "$dir/$file" ]]; then
        echo "Expected a regular $file from bash deploy/init.sh k3s" >&2
        exit 1
    fi
done
# This workflow only transfers a fresh empty repository, never existing history.
unexpected=$(find "$dir/vault/repo" -type l -o -type f ! -path '*/repo/config' ! -path '*/repo/keys/*')
if [ -n "$unexpected" ] || [ ! -d "$dir/vault/repo/keys" ]; then
    echo "Expected a new, empty repository" >&2
    exit 1
fi
kube() { kubectl --context="$context" --namespace="$namespace" "$@"; }
kubectl --context="$context" wait --for=create storageclass/local-path --timeout=60s
kubectl --context="$context" create namespace "$namespace"
# Even pods without a token require the namespace controller's service account.
kube wait --for=create serviceaccount/default --timeout=90s
kube create -f deploy/k3s/storage.yaml
kube create -f deploy/k3s/seed.yaml
remove_seed() { kube delete pod backup-hub-seed --ignore-not-found --timeout=90s; }
trap remove_seed EXIT
kube wait --for=condition=Ready pod/backup-hub-seed --timeout=180s
COPYFILE_DISABLE=1 tar -C "$dir/vault" -cf - repo | kube exec -i backup-hub-seed -- sh -ec '
    umask 077
    cd /vault
    test ! -e repo && test ! -L repo || exit 1
    mkdir staging
    tar -xf - -C staging
    test -s staging/repo/config
    mv staging/repo repo
    rmdir staging
'
remove_seed
trap - EXIT

# Limit the initial credentials to the required files for each role.
role_secret() {
    local name=$1 file
    shift
    local args=()
    for file in "$@"; do args+=("--from-file=$dir/$file"); done
    kube create secret generic "$name" "${args[@]}"
}
role_secret backup-hub "${hub_files[@]}"
kube create secret generic backup-projects --from-file="$dir/hub/projects"
role_secret backup-worker "${worker_files[@]}"
kube create configmap backup-sample --from-file="$dir/files/proof.txt"
kube apply -k deploy/k3s
kube rollout status deployment/backup-hub --timeout=180s
kube rollout status deployment/backup-worker --timeout=180s
