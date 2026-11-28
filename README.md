# Silicon Queue

**License-aware scheduling for chip verification on Kubernetes.**

EDA regressions compete for floating tool licenses as well as compute. Silicon Queue admits a verification Job only when its license pool can satisfy the entire request. It works before pod placement, so Kubernetes still handles node selection, resource requests, and Job lifecycle.

The demo runs Icarus Verilog against a 4-bit ALU and checks all **1,024 input and opcode combinations**. A two-token regression makes a one-token simulation wait while a separate license pool continues dispatching. The two pools model license entitlements, and all three demo Jobs run the same ALU testbench.

## Tapeout gate

**Catch a bad RTL candidate even when the regression dashboard looks green.** Silicon Queue controls when jobs run. The Go `tapeout-gate` command controls whether their evidence is sufficient to advance a candidate. A candidate manifest binds the RTL and testbench digests to a verification run ID. The policy defines required shards, their trusted signing keys, and minimum verified vector counts.

Each signed shard report binds its verdict and vector count to the exact candidate manifest, policy, and verification-log digest. The gate emits a JSON decision and exits with code 3 when evidence is missing, duplicated, stale, forged, insufficient, or failing. A malformed input exits with code 1. A valid complete evidence set exits with code 0.

### Reproduce a carry-bit escape

With Go 1.25+, Icarus Verilog, and OpenSSL installed, run:

```bash
bash demo/tapeout.sh
```

| Scenario | Release decision |
| --- | --- |
| Four signed shards covering 1,024 ALU vectors for the correct RTL | Eligible |
| Passing results from the baseline attached to faulty RTL | Blocked because the candidate digest differs |
| Arithmetic shard omitted from the result set | Blocked because required evidence is missing |
| Fresh results for an injected carry-bit bug | Blocked after simulation observes `1 + 15 = 0` instead of `16` |

The demo uses two ephemeral signer identities and runs locally. The Kubernetes scheduler demo remains usable independently. A production integration would run shards through isolated verification workers, have the workers verify artifact digests before signing, and store reports and logs under immutable artifact IDs. CI would consume the gate's exit code at the promotion boundary. Keep signing keys and the policy in a trusted control plane. Signatures establish who attested to the result and which inputs they claimed to verify. Test quality, independence, toolchain provenance, and actual log retention are separate requirements for signoff.

## Run the demo

Prerequisites are Docker, [kind](https://kind.sigs.k8s.io/), and [kubectl](https://kubernetes.io/docs/tasks/tools/).

```bash
git clone https://github.com/sbashir990/silicon-queue.git
cd silicon-queue
kind create cluster --name silicon-queue
bash demo/smoke.sh
```

The smoke test builds and loads both images, submits the suspended Jobs, and checks that the small simulation is still suspended while the regression holds both simulation licenses. It then waits for all Jobs to finish and verifies each testbench's output.

In a second terminal, observe the queue during the run.

```bash
kubectl --context kind-silicon-queue -n silicon-queue port-forward deploy/silicon-queue 8080:8080
```

```bash
curl -fsS http://localhost:8080/queue | jq
kubectl --context kind-silicon-queue -n silicon-queue get jobs
kubectl --context kind-silicon-queue -n silicon-queue logs job/regression
```

`/queue` reports the timestamp, configured capacity, tokens reserved in the latest reconciled snapshot, and decisions for suspended Jobs. A `dispatch` decision is a proposed transition. A Job with `spec.suspend=false` has been admitted. Scheduler logs record successful admission. The HTTP endpoints also include `/healthz` and `/readyz`.

Delete the demo cluster when finished.

```bash
kind delete cluster --name silicon-queue
```

## How dispatch works

```mermaid
flowchart TD
    A["List managed Jobs"] --> B["Account for active reservations"]
    B --> C["Rank suspended Jobs"]
    C --> D{"Enough tokens in this pool?"}
    D -->|Yes| E["Resume Job with version check"]
    D -->|No| F["Defer Job and report reason"]
```

1. **Account for existing work.** Every managed, unsuspended Job holds its declared tokens until Kubernetes reports `Complete` or `Failed`. This includes Jobs whose Pods are pending, retrying, or waiting to terminate before a terminal condition. Reservations are reconstructed from Kubernetes on every pass and survive normal controller restarts.
2. **Rank the queue.** Base priority ranges from 0 to 100. Each minute of waiting adds one point up to 100. Ties favor the oldest creation timestamp, then the Job name.
3. **Backfill and drain.** Smaller Jobs can use capacity left idle by a blocked request. Once a blocked request reaches effective priority 100, its pool stops admitting later Jobs until enough tokens become available. Other pools continue dispatching.
4. **Commit conditionally.** Each admission patches `spec.suspend` with the Job's observed `resourceVersion`. On a conflict or uncertain write outcome, the controller stops dispatching for that pass and recalculates from a fresh list. The API list is paginated, and the planner costs `O(N + Q log Q)` for `N` listed Jobs and `Q` valid queued Jobs.

## Submit a workload

Submit a `batch/v1` Job in the controller namespace. Keep license-consuming concurrency at one for these templates, or set the token count to cover the Job's full concurrent usage.

| Field | Value |
| --- | --- |
| `spec.suspend` | `true` at submission |
| `metadata.labels["silicon-queue.io/managed"]` | `"true"` |
| `metadata.annotations["silicon-queue.io/pool"]` | Name from the controller's `LICENSE_POOLS` map |
| `metadata.annotations["silicon-queue.io/tokens"]` | Positive whole number, written as a string |
| `metadata.annotations["silicon-queue.io/priority"]` | Optional integer string from `"0"` to `"100"`, default `"0"` |

See [demo/jobs.yaml](demo/jobs.yaml) for runnable examples. The [Deployment](deploy/controller.yaml) configures two simulation tokens, one lint token, and a two-second polling interval by default.

## Operating model

This is a single-controller design for a trusted namespace. The Deployment uses one replica and the Recreate strategy. The controller must be the sole writer of admission decisions. Keep the management label and reservation annotations stable and let admitted Jobs reach a terminal condition before cleanup. Out-of-band resume, suspension, or deletion can invalidate accounting. An active Job with unreadable reservation metadata stops new admissions until it is corrected.

License counts represent scheduler-side reservations. Vendor license checkout and reconciliation, enforcement against external consumers, admission-policy enforcement, and high-availability coordination would require additional integration. Keep the queue endpoint internal because it exposes workload names and scheduling decisions.

## Development

```bash
go vet ./...
go test -race ./...
go test ./internal/queue -run '^$' -bench BenchmarkSchedule10K -benchmem
```

The Go controller has zero external Go module dependencies. Tests cover priority backfill, pool draining, license release after terminal failure, invalid active reservations, paginated API reads, and conditional write conflicts. CI also defines the kind smoke test for controller-to-workload verification.
