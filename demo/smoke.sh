#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
cluster="${1:-silicon-queue}"
context="kind-${cluster}"
kube=(kubectl --context "$context" -n silicon-queue)

docker build -t silicon-queue:dev .
docker build -t silicon-queue-alu:dev demo
kind load docker-image --name "$cluster" silicon-queue:dev silicon-queue-alu:dev

# Queue the complete batch before installing the controller so every job
# competes in the same reconciliation pass.
kubectl --context "$context" create namespace silicon-queue --dry-run=client -o yaml | kubectl --context "$context" apply -f -
"${kube[@]}" create -f demo/jobs.yaml
kubectl --context "$context" apply -f deploy/controller.yaml
"${kube[@]}" rollout status deployment/silicon-queue --timeout=120s
"${kube[@]}" wait --for=jsonpath='{.spec.suspend}'=false job/regression job/independent-check --timeout=30s
if [[ $("${kube[@]}" get job smoke -o jsonpath='{.spec.suspend}') != true ]]; then
  echo "Expected smoke job to wait while regression holds both licenses" >&2
  exit 1
fi
"${kube[@]}" wait --for=condition=complete jobs --all --timeout=180s
for job in regression smoke independent-check; do
  "${kube[@]}" logs "job/$job" | grep -F 'PASS: verified 1024 ALU vectors'
done
