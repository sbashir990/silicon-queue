package impact

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"testing"

	"github.com/sbashir990/silicon-queue/internal/gate"
)

func TestReceiptAuthenticityAndInvalidation(t *testing.T) {
	public, secret, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	input := Inputs{Shard: "add", Source: gate.Digest([]byte("expanded HDL")), Compiler: "compiler", Runtime: "runtime", Vectors: 256}
	if err := Save(dir, input, "PASS: 256 vectors", secret); err != nil {
		t.Fatal(err)
	}
	receipt, miss, err := Load(dir, input, public)
	if err != nil || miss != "" {
		t.Fatalf("expected cache hit: %q, %v", miss, err)
	}
	changed := input
	changed.Source = gate.Digest([]byte("different expansion"))
	if _, miss, err := Load(dir, changed, public); err != nil || miss == "" {
		t.Fatalf("expected changed input to miss: %q, %v", miss, err)
	}
	receipt.Log = "tampered"
	bytes, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receiptPath(dir, input), bytes, 0600); err != nil {
		t.Fatal(err)
	}
	if _, miss, err := Load(dir, input, public); err != nil || miss != "unverifiable cached evidence" {
		t.Fatalf("expected tampered evidence to miss: %q, %v", miss, err)
	}
}
