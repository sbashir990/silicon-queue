# Silicon Queue

**License-aware scheduling for chip verification on Kubernetes.**

EDA regressions compete for floating tool licenses as well as compute. Silicon Queue admits a verification Job only when its license pool can satisfy the entire request. It works before pod placement, so Kubernetes still handles node selection, resource requests, and Job lifecycle.

The demo runs Icarus Verilog against a 4-bit ALU and checks all **1,024 input and opcode combinations**. A two-token regression makes a one-token simulation wait while a separate license pool continues dispatching. The two pools model license entitlements, and all three demo Jobs run the same ALU testbench.

## Selective verification and signed reuse

```bash
bash demo/impact.sh
```

This interview demo requires Go 1.25+, Bash, Python 3, and Icarus Verilog. It starts with four passing shards, then changes only a generated header. A planner using the four shard filenames alone would reuse every pass. The generated width truncates the carry in `1 + 15`, and the selective planner finds it by rerunning only the arithmetic shard.

| Strategy | Candidate simulations | Result |
| --- | ---: | --- |
| Compare only primary source filenames | 0 | Stale results would mask the failure |
| Rerun every shard | 4 | Reject on arithmetic failure |
| Check expanded inputs and signed receipts | 1 | Same rejection with three unaffected results reused |

The Go planner fingerprints the actual Icarus preprocessor output, including generated headers and testbench includes. The fingerprint also binds the shard name, expected vector count, and compiler/runtime executable and version identities. A versioned policy binds the fixed command recipe. On a miss, the compiler consumes the same expanded file that was hashed. Cached passes reuse the tapeout gate's signed evidence format, and a hit requires verification of the archived log digest as well as its signature. Results explain the decision for each shard and report preprocessing and compile/simulation timings separately.

`full` always executes. `reuse` executes on a miss, including missing or invalid evidence. `audit` independently reruns all cache hits, reports any failing check, and removes that fingerprint's contradicted receipt. The demo runs a successful audit of all four baseline hits. The candidate command exits 0 when verification passes, 3 on a failed simulation, and 1 on a runner or input error.

This implementation is a local proof of concept for trusted, deterministic, self-contained workloads. For fleet-wide reuse, pin complete toolchain and environment identities (including support binaries and libraries), isolate workers, and declare every runtime input, including memory images, DPI plugins, and random seeds. Protect the signer and policy outside the candidate workspace. The reuse rule is exact fingerprint equality. Equivalence-based reuse, shared cache coordination, and automated Kubernetes dispatch are future integration points. The observed savings are three simulator invocations on the fixture, with four preprocessing passes still required.

## Interview demo

Run one command with Go 1.25+, Bash, OpenSSL, Python 3, Icarus Verilog, and Yosys installed.

```bash
bash demo/interview.sh
```

| Demo | What to show | Local result |
| --- | --- | --- |
| RTL optimization | Yosys SAT equivalence of the original and compact ALU | Same outputs on all 1,024 binary input combinations |
| Synthesis comparison | Generic cell count using the same flow on both implementations | 74 to 60 cells with Yosys 0.23 |
| Defect containment | Replay signed passing results, omit a shard, and run a real carry regression | Three distinct reasons to block |
| Verification cost | Compare a full run with a staged run that halts after the first failing shard | Four to one shards for the injected defect |
| Healthy control | Run the staged policy on correct RTL | All four required shards still execute and the gate passes |

The compact implementation uses an opcode mux tree in place of the baseline's case decoding. Generic cell count is a design-size proxy. Physical area, timing, and power require a technology-mapped flow. The 75% work reduction is the count of skipped shards for this fault. Dollar savings depend on actual runner prices, license billing, and shard runtimes. In a production queue, gate expensive fan-out on a fast sentinel suite where failure is decisive, while parallelizing the remaining checks after the sentinel passes.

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

`/queue` reports the timestamp, configured capacity, tokens reserved in the latest reconciled snapshot, and decisions for suspended Jobs. A `dispatch` decision is a proposed transition. A Job with `spec.suspend=false` has been admitted. Scheduler logs record the number of confirmed admissions per pass. The HTTP endpoints also include `/healthz` and `/readyz`.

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
3. **Backfill and drain.** Smaller Jobs can use capacity left idle by a blocked request. Once a blocked request reaches effective priority 100, its required features stop admitting later Jobs until the entire request fits. Other pools continue dispatching.
4. **Pack equal-priority peers.** Preserve the first eligible Job and fill license gaps when a bounded selection can use the remaining capacity exactly.
5. **Commit conditionally.** Each admission patches `spec.suspend` with the Job's observed `resourceVersion`. On a conflict or uncertain write outcome, the controller stops dispatching for that pass and recalculates from a fresh list. The API list is paginated, and the planner costs `O(N + Q log Q)` for `N` listed Jobs and `Q` valid queued Jobs with a fixed maximum bundle size.

## Exact-fill license backfill

Verification batches can contain a mix of shard sizes that strand paid license capacity. Silicon Queue keeps the first eligible Job in place, then looks at up to 15 contiguous peers with the same effective priority and license pool. A bounded subset-sum search changes their admission order only if it can fill the remaining tokens exactly and FIFO would leave a gap in that window. Aged Jobs and pools needed by queued multi-feature Jobs keep the original admission policy. The solver runs only when the remaining capacity is at most 256 tokens.

| Synthetic queue with 10 free simulation tokens | Admitted token requests | Reservations |
| --- | --- | --- |
| FIFO within priority | 1 + 6 | 7/10 |
| Exact-fill backfill | 1 + 5 + 4 | 10/10 |

`/queue` exposes `PackingWindowGain` per pool when a packing choice improves the local window. It measures planned reservations relative to FIFO within that window. Compare real utilization and verification completion times using vendor checkout telemetry and representative job durations.

Reproduce the comparison with:

```bash
go test ./internal/queue -run TestPackingFillsLicenseGapAndKeepsHead -v
go test ./internal/queue -run '^$' -bench 'Benchmark(LicensePacking|Schedule10K)' -benchmem
```

## Submit a workload

Submit a `batch/v1` Job in the controller namespace. Keep license-consuming concurrency at one for these templates, or set the token count to cover the Job's full concurrent usage.

| Field | Value |
| --- | --- |
| `spec.suspend` | `true` at submission |
| `metadata.labels["silicon-queue.io/managed"]` | `"true"` |
| `metadata.annotations["silicon-queue.io/pool"]` | Name from the controller's `LICENSE_POOLS` map |
| `metadata.annotations["silicon-queue.io/tokens"]` | Positive whole number, written as a string |
| `metadata.annotations["silicon-queue.io/priority"]` | Optional integer string from `"0"` to `"100"`, default `"0"` |

See [demo/jobs.yaml](demo/jobs.yaml) for runnable examples. The [Deployment](deploy/controller.yaml) configures two simulation tokens, one formal token, one lint token, and a two-second polling interval by default.

## Production deployment

The [operations guide](docs/operations.md) covers rollout, alerting, recovery, and the validation required before connecting real EDA tools. The [production overlay](deploy) is the base for registry-backed deployment. Install the Kubernetes admission policy to protect managed Jobs against out-of-band resumption, changes to license requirements, and premature deletion.

A workload can request an atomic feature bundle by setting `silicon-queue.io/licenses: '{"simulation":2,"formal":1}'` in place of the single-pool annotations. An aged bundle drains all its required features while unrelated features remain available. This avoids holding one feature while waiting indefinitely for another.

The controller exposes Prometheus metrics for license capacity and usage, queue depth and age, admission counts, and reconciliation outcomes. The active reservation snapshot is rebuilt from the Kubernetes API after restart. The deployment uses one dispatcher per inventory. Vendor enforcement, shared-pool high availability, and worker-backed signing are integration boundaries for a production installation.

## Development

```bash
go vet ./...
go test -race ./...
go test ./internal/queue -run '^$' -bench BenchmarkSchedule10K -benchmem
```

The Go controller has zero external Go module dependencies. Tests cover priority backfill, pool draining, license release after terminal failure, invalid active reservations, paginated API reads, and conditional write conflicts. CI also defines the kind smoke test for controller-to-workload verification.
