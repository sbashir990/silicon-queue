// Package impact tracks reusable verification results for exact simulator inputs.
package impact

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sbashir990/silicon-queue/internal/gate"
)

// Inputs covers both the compile and execution recipe. Source is the digest
// of the actual preprocessor output consumed by the compiler.
type Inputs struct {
	Shard, Source, Compiler, Runtime string
	Vectors                          int
}

func (i Inputs) Fingerprint() string {
	data, _ := json.Marshal(i)
	return gate.Digest(data)
}

const policy = "silicon-queue/impact/iverilog-g2012-v1"

type Receipt struct {
	Evidence gate.Evidence
	Log      string
}

func Load(dir string, inputs Inputs, key ed25519.PublicKey) (Receipt, string, error) {
	data, err := os.ReadFile(receiptPath(dir, inputs))
	if os.IsNotExist(err) {
		return Receipt{}, "no matching input fingerprint", nil
	}
	if err != nil {
		return Receipt{}, "", err
	}
	receipt, err := gate.Parse[Receipt](data)
	if err != nil || !valid(receipt, inputs, key) {
		return Receipt{}, "unverifiable cached evidence", nil
	}
	return receipt, "", nil
}

func binding(inputs Inputs, key ed25519.PublicKey) ([]byte, []byte) {
	candidate, _ := json.Marshal(gate.Candidate{
		RunID: inputs.Fingerprint(), Artifacts: map[string]string{"preprocessed": inputs.Source},
	})
	policyData, _ := json.Marshal(gate.Policy{
		Signers:  map[string]string{policy: base64.StdEncoding.EncodeToString(key)},
		Required: map[string]gate.Check{inputs.Shard: {Signer: policy, MinVectors: inputs.Vectors}},
	})
	return candidate, policyData
}

func valid(receipt Receipt, inputs Inputs, key ed25519.PublicKey) bool {
	candidate, policyData := binding(inputs, key)
	statement := receipt.Evidence.Statement
	if statement.Log != gate.Digest([]byte(receipt.Log)) || statement.Vectors != inputs.Vectors {
		return false
	}
	result, err := gate.Evaluate(candidate, policyData, []gate.Evidence{receipt.Evidence})
	return err == nil && result.Eligible
}

func Save(dir string, inputs Inputs, log string, key ed25519.PrivateKey) error {
	candidate, policyData := binding(inputs, key.Public().(ed25519.PublicKey))
	evidence := gate.Sign(gate.Statement{
		Candidate: gate.Digest(candidate), Policy: gate.Digest(policyData),
		Check: inputs.Shard, Signer: policy, Passed: true, Vectors: inputs.Vectors,
		Log: gate.Digest([]byte(log)),
	}, key)
	data, err := json.Marshal(Receipt{Evidence: evidence, Log: log})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(f.Name(), receiptPath(dir, inputs)); err != nil {
		return fmt.Errorf("publish receipt: %w", err)
	}
	return nil
}

func Remove(dir string, inputs Inputs) error {
	if err := os.Remove(receiptPath(dir, inputs)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func receiptPath(dir string, inputs Inputs) string {
	return filepath.Join(dir, inputs.Fingerprint()+".json")
}
