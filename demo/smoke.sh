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
kubectl --context "$context" apply -f deploy/admission.yaml
# Wait until the binding denies a direct resume before trusting it.
for attempt in {1..30}; do
  result=$("${kube[@]}" patch --local -f demo/jobs.yaml --type merge -p '{"spec":{"suspend":false}}' -o yaml |
    "${kube[@]}" create --dry-run=server -f - 2>&1 || true)
  if [[ "$result" == *"Managed Jobs must be created suspended"* ]]; then
    break
  fi
  if [[ "$attempt" == 30 ]]; then
    echo "Admission policy did not deny an unsuspended submission: $result" >&2
    exit 1
  fi
  sleep 1
done
"${kube[@]}" create -f demo/jobs.yaml
if result=$("${kube[@]}" patch job smoke --type merge -p '{"spec":{"suspend":false}}' --dry-run=server 2>&1) ||
    [[ "$result" != *"Only Silicon Queue may resume"* ]]; then
  echo "Expected admission to reject a direct resume: $result" >&2
  exit 1
fi
kubectl --context "$context" apply -f deploy/controller.yaml
"${kube[@]}" rollout status deployment/silicon-queue --timeout=120s
"${kube[@]}" wait --for=jsonpath='{.spec.suspend}'=false job/regression job/independent-check --timeout=30s
if result=$("${kube[@]}" delete job regression --dry-run=server 2>&1) ||
    [[ "$result" != *"Admitted Jobs may be deleted after"* ]]; then
  echo "Expected admission to reject deletion of a running regression: $result" >&2
  exit 1
fi
if [[ $("${kube[@]}" get job smoke -o jsonpath='{.spec.suspend}') != true ]]; then
  echo "Expected smoke job to wait while regression holds both licenses" >&2
  exit 1
fi
"${kube[@]}" wait --for=condition=complete jobs --all --timeout=180s
for job in regression smoke independent-check; do
  "${kube[@]}" logs "job/$job" | grep -F 'PASS: verified 1024 ALU vectors'
done
