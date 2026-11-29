#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

go build -o "$work/impact-plan" ./cmd/impact-plan
go build -o "$work/tapeout-gate" ./cmd/tapeout-gate
"$work/tapeout-gate" keygen -key "$work/demo.key" >/dev/null
cp -R demo/impact "$work/baseline"
cp -R demo/impact "$work/candidate"
printf '`define ADD_RESULT_BITS 4\n' > "$work/candidate/generated_width.vh"

run() {
  local mode=$1 revision=$2 output=$3
  "$work/impact-plan" -mode "$mode" -root "$work/$revision" \
    -plan demo/impact/plan.json -cache "$work/receipts" -key "$work/demo.key" > "$output"
}

echo '=== Establish a signed baseline ==='
run full baseline "$work/baseline.json"

echo '=== Filename-only cache would reuse every result ==='
for file in add.v xor.v and.v compare.v; do
  cmp "$work/baseline/$file" "$work/candidate/$file"
  printf '%-10s unchanged\n' "$file"
done

echo '=== Impact planner detects the generated-width change ==='
status=0
run reuse candidate "$work/impact.json" || status=$?
[[ $status == 3 ]]
cat "$work/impact.json"

echo '=== Full rerun catches the same failure ==='
status=0
run full candidate "$work/full.json" || status=$?
[[ $status == 3 ]]

echo '=== Shadow audit independently reruns all baseline cache hits ==='
run audit baseline "$work/audit.json"

python3 - "$work" <<'PY'
import json
import sys
from pathlib import Path

work = Path(sys.argv[1])

def report(name):
    return json.loads((work / f"{name}.json").read_text())

baseline = report("baseline")
impact = report("impact")
full = report("full")
audit = report("audit")
if not baseline["Eligible"] or baseline["Ran"] != 4:
    raise SystemExit("Baseline failed")
if impact["Eligible"] or impact["Ran"] != 1 or impact["Reused"] != 3:
    raise SystemExit("Expected one affected shard and three verified cache hits")
if full["Eligible"] or full["Ran"] != 4:
    raise SystemExit("Expected a complete rerun to reach the same rejection")
for candidate in (impact, full):
    failures = [r for r in candidate["Results"] if not r["Passed"]]
    if len(failures) != 1 or failures[0]["Shard"] != "add" or "got=0 expected=16" not in failures[0]["Failure"]:
        raise SystemExit("Expected the arithmetic carry regression")
if not audit["Eligible"] or audit["Ran"] != 4 or any(r["Action"] != "audit" for r in audit["Results"]):
    raise SystemExit("Expected four successful shadow audits")
print("Full rerun: 4 simulations. Selective rerun: 1 simulation + 3 signed cache hits.")
for label, decision in (("Full", full), ("Selective", impact)):
    preprocess = sum(r["PreprocessMicroseconds"] for r in decision["Results"])
    execute = sum(r.get("CompileAndSimulateMicroseconds", 0) for r in decision["Results"])
    print(f"{label:9} local preprocess {preprocess / 1000:6.1f} ms, compile/simulate {execute / 1000:6.1f} ms")
print("Both rejected the candidate. Shadow audit independently confirmed all four baseline hits.")
PY
