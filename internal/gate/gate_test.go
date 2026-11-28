package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"testing"
)

func encode(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestEvaluate(t *testing.T) {
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	candidate := encode(t, Candidate{"run-1", map[string]string{"alu.v": Digest([]byte("RTL"))}})
	policy := encode(t, Policy{
		Signers:  map[string]string{"worker": base64.StdEncoding.EncodeToString(public)},
		Required: map[string]Check{"arithmetic": {Signer: "worker", MinVectors: 256}},
	})
	statement := Statement{Digest(candidate), Digest(policy), "arithmetic", "worker", true, 256, Digest([]byte("log"))}
	valid := Sign(statement, key)
	tampered := valid
	tampered.Statement.Vectors++
	short := statement
	short.Vectors = 255
	failed := statement
	failed.Passed = false
	stale := statement
	stale.Candidate = Digest([]byte("old manifest"))
	changedPolicy := statement
	changedPolicy.Policy = Digest([]byte("old policy"))
	for _, test := range []struct {
		name    string
		records []Evidence
		reason  string
	}{
		{"complete", []Evidence{valid}, ""},
		{"missing", nil, "arithmetic: missing evidence"},
		{"duplicate", []Evidence{valid, valid}, "arithmetic: duplicate evidence"},
		{"tampered", []Evidence{tampered}, "arithmetic: invalid signature"},
		{"forged", []Evidence{Sign(statement, other)}, "arithmetic: invalid signature"},
		{"coverage", []Evidence{Sign(short, key)}, "arithmetic: insufficient verified vectors"},
		{"failed", []Evidence{Sign(failed, key)}, "arithmetic: verification failed"},
		{"replay", []Evidence{Sign(stale, key)}, "arithmetic: candidate mismatch"},
		{"changed policy", []Evidence{Sign(changedPolicy, key)}, "arithmetic: policy mismatch"},
	} {
		t.Run(test.name, func(t *testing.T) {
			decision, err := Evaluate(candidate, policy, test.records)
			if err != nil {
				t.Fatal(err)
			}
			expected := []string{}
			if test.reason != "" {
				expected = append(expected, test.reason)
			}
			if decision.Eligible != (test.reason == "") || !reflect.DeepEqual(decision.Reasons, expected) {
				t.Fatalf("unexpected decision: %+v", decision)
			}
		})
	}
}
