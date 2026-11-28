#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

run_yosys() {
  if ! yosys -Q -T -p "$1" > "$work/yosys.log" 2>&1; then
    cat "$work/yosys.log" >&2
    return 1
  fi
}

echo '=== Formal equivalence of the original and compact ALU ==='
run_yosys 'read_verilog demo/alu.v demo/alu_compact.v; proc; miter -equiv -flatten alu alu_compact alu_miter; hierarchy -top alu_miter; opt; sat -verify -prove trigger 0'
echo 'PASS: identical outputs for all 1,024 binary input and opcode combinations'

echo '=== Compare generic synthesis cell counts ==='
for module in alu alu_compact; do
  output="$work/$module.json"
  run_yosys "read_verilog demo/$module.v; synth -top $module -noabc; write_json \"$output\""
done
python3 - "$work" <<'PY'
import json
import sys
from pathlib import Path

directory = Path(sys.argv[1])

def cells(module):
    netlist = json.loads((directory / f"{module}.json").read_text())
    return len(netlist["modules"][module]["cells"])

baseline = cells("alu")
compact = cells("alu_compact")
print(f"Generic cells: {baseline} -> {compact} ({(baseline - compact) / baseline:.1%} fewer)")
if not 0 < compact < baseline:
    raise SystemExit("Expected a positive cell reduction on this synthesis flow")
PY

bash demo/tapeout.sh
