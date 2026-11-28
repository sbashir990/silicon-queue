#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
gate="$work/tapeout-gate"
go build -o "$gate" ./cmd/tapeout-gate

arithmetic=$("$gate" keygen -key "$work/arithmetic.key")
logic=$("$gate" keygen -key "$work/logic.key")
policy="$work/policy.json"
cat > "$policy" <<JSON
{
  "signers": {"arithmetic": "$arithmetic", "logic": "$logic"},
  "required": {
    "add": {"signer": "arithmetic", "min_vectors": 256},
    "xor": {"signer": "logic", "min_vectors": 256},
    "and": {"signer": "logic", "min_vectors": 256},
    "compare": {"signer": "arithmetic", "min_vectors": 256}
  }
}
JSON

digest() {
  local output
  output=$(openssl dgst -sha256 "$1")
  printf '%s' "${output##* }"
}

manifest() {
  local name=$1 rtl=$2
  cat > "$work/$name.json" <<JSON
{
  "run_id": "$(basename "$work")-$name",
  "artifacts": {
    "alu.v": "$(digest "$rtl")",
    "alu_tb.v": "$(digest demo/alu_tb.v)"
  }
}
JSON
}

verify() {
  local name=$1 rtl=$2 stop_on_failure=${3:-false} check signer status vectors log
  local -a checks=(add xor and compare)
  local -a signers=(arithmetic logic logic arithmetic)
  iverilog -g2012 -s alu_tb -o "$work/$name.vvp" "$rtl" demo/alu_tb.v
  for opcode in "${!checks[@]}"; do
    check=${checks[$opcode]}
    signer=${signers[$opcode]}
    log="$work/$name-$check.log"
    status=false
    vectors=0
    if vvp "$work/$name.vvp" "+opcode=$opcode" > "$log" 2>&1 &&
       grep -Fxq 'PASS: verified 256 ALU vectors' "$log"; then
      status=true
      vectors=256
    fi
    "$gate" sign -key "$work/$signer.key" -signer "$signer" -check "$check" \
      -candidate "$work/$name.json" -policy "$policy" -log "$log" \
      -passed="$status" -vectors "$vectors" > "$work/$name-$check.json"
    if [[ "$stop_on_failure" == true && "$status" == false ]]; then
      break
    fi
  done
}

assert_blocked() {
  local expected=$1 output status=0
  shift
  output=$("$gate" evaluate "$@") || status=$?
  printf '%s\n' "$output"
  if [[ $status != 3 ]] || ! grep -Fq "$expected" <<< "$output"; then
    echo "Expected exit code 3 with reason: $expected" >&2
    exit 1
  fi
}

echo "=== Baseline RTL is eligible ==="
manifest baseline demo/alu.v
verify baseline demo/alu.v
"$gate" evaluate -candidate "$work/baseline.json" -policy "$policy" "$work"/baseline-*.json

# A plausible width regression drops carry out of a four-bit adder.
sed "s/{1'b0, a} + {1'b0, b}/((a + b) \& 4'hf)/" demo/alu.v > "$work/mutant.v"
manifest mutant "$work/mutant.v"

echo "=== Replayed passing results are blocked ==="
assert_blocked 'add: candidate mismatch' -candidate "$work/mutant.json" \
  -policy "$policy" "$work"/baseline-*.json

echo "=== Missing shard is blocked ==="
assert_blocked 'add: missing evidence' -candidate "$work/baseline.json" \
  -policy "$policy" "$work"/baseline-{and,compare,xor}.json

echo "=== Fresh simulation catches the dropped carry ==="
verify mutant "$work/mutant.v"
cat "$work/mutant-add.log"
assert_blocked 'add: verification failed' -candidate "$work/mutant.json" \
  -policy "$policy" "$work"/mutant-*.json

echo "=== Fail-fast policy saves verification work on the rejected candidate ==="
manifest staged "$work/mutant.v"
verify staged "$work/mutant.v" true
full=("$work"/mutant-*.json)
staged=("$work"/staged-*.json)
assert_blocked 'add: verification failed' -candidate "$work/staged.json" \
  -policy "$policy" "${staged[@]}"
if (( ${#full[@]} != 4 || ${#staged[@]} != 1 )); then
  echo "Unexpected work count" >&2
  exit 1
fi
skipped=$((${#full[@]} - ${#staged[@]}))
printf 'Verification shards run: %d -> %d (%d%% fewer for this failing candidate)\n' \
  "${#full[@]}" "${#staged[@]}" "$((100 * skipped / ${#full[@]}))"
echo "With equal runner and license time per shard, the modeled shard cost falls by the same percentage."

echo "=== Fail-fast policy still requires complete evidence for a healthy candidate ==="
manifest stagedgood demo/alu.v
verify stagedgood demo/alu.v true
"$gate" evaluate -candidate "$work/stagedgood.json" -policy "$policy" "$work"/stagedgood-*.json
