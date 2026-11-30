# Silicon Queue operations

## Deploy to a dedicated namespace

Use Kubernetes 1.30 or later with ValidatingAdmissionPolicy enabled. The shipped policy and service-account identity target the `silicon-queue` namespace. Install the admission resources with an identity authorized to manage cluster-scoped policies. Limit Job status updates, Pod deletion, and Deployment changes to trusted operators and Kubernetes controllers.

1. Build the controller with `docker build -t "$IMAGE" .`, push the image to your registry, and resolve its digest.
2. In a deployment checkout, set the `silicon-queue` image to that digest and replace `LICENSE_POOLS` using the Kustomize overlay. Use dedicated license capacity and size counts from the vendor entitlement assigned to this queue.
3. Apply `deploy/admission.yaml` first. Confirm a server-side dry-run submission with `spec.suspend=false` is denied. Then apply the rendered controller manifests and check its rollout and readiness.
4. Submit a canary using the production verification image. Check the completed Job, its verification output, the reservation gauge, and the vendor checkout log.

One controller replica owns a namespace and its assigned license inventory. Keep the Recreate strategy and wait for the old process to stop on operator-driven replacement. A Job resource version prevents stale updates to that Job. Two dispatchers admitting different Jobs against the same inventory can oversubscribe it. Never force-delete a controller Pod until the old process is confirmed stopped. Use distinct, disjoint license entitlements when running independent installations.

## Observe and recover

Scrape `/metrics` inside the cluster and keep `/queue` internal. Start with alerts for a stale last-success timestamp, repeated reconcile errors, invalid active reservations, reserved tokens exceeding capacity, and queue age above your team’s SLO. Jobs can appear as planned admissions in `/queue` before a write is confirmed. Inspect `spec.suspend` to confirm admission.

| Symptom | Action |
| --- | --- |
| API timeout or conflict | Check controller logs and API health. The next pass lists Jobs again and accounts for writes the API may already have committed. |
| Readiness fails and reservations are invalid | Inspect active Jobs and restore the previous pool configuration if a required feature was removed. Leave dispatch paused until usage can be reconstructed. |
| Aged workload is waiting | Inspect its entire feature bundle and active Jobs for those features. The queue drains every required feature once the workload reaches the priority cap. |
| Active workload must be stopped | Set its Job deadline, wait for `Failed` and verify worker termination. Delete the Job once the terminal condition appears. The admission policy rejects direct deletion of a running managed Job. |
| Roll back the controller | Stop dispatch first, confirm the previous controller process is gone, and keep the admission policy installed. Roll back to a release that understands every active reservation format. |

Set Job deadlines, bounded retries, resource requests, and a TTL for finished Jobs in workload templates. Capacity is reserved for the whole declared workload, including max parallel Pods and any tool processes each Pod launches. Worker images must check out real vendor licenses and report failures. Prevent unrelated workloads or external consumers from sharing the assigned entitlement.

## Failure exercise

Run `bash demo/smoke.sh` on an empty kind cluster. The regression requests a bundle of simulation and formal tokens. An independent lint Job can start while a smaller simulation Job waits. The smoke test checks admission denial and all three verification outputs. `go test -race ./...` also exercises a write that commits at the server but loses its response.

Before a live rollout, exercise controller loss during a running workload and compare observed reservations with vendor checkouts. Validate actual vendor checkout behavior, tenant isolation, worker image provenance, artifact retention, and signing-key custody in the target environment. The signed tapeout examples use local demonstration identities.
