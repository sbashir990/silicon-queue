// Package gate checks signed verification evidence against a release policy.
package gate

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Candidate is an immutable manifest. The run ID distinguishes verification
// attempts for the same RTL, and the artifact digests identify the inputs.
type Candidate struct {
	RunID     string            `json:"run_id"`
	Artifacts map[string]string `json:"artifacts"`
}

type Check struct {
	Signer     string `json:"signer"`
	MinVectors int    `json:"min_vectors"`
}

type Policy struct {
	Signers  map[string]string `json:"signers"`
	Required map[string]Check  `json:"required"`
}

type Statement struct {
	Candidate string `json:"candidate_sha256"`
	Policy    string `json:"policy_sha256"`
	Check     string `json:"check"`
	Signer    string `json:"signer"`
	Passed    bool   `json:"passed"`
	Vectors   int    `json:"vectors"`
	Log       string `json:"log_sha256"`
}

type Evidence struct {
	Statement Statement `json:"statement"`
	Signature string    `json:"signature"`
}

type Decision struct {
	Eligible  bool     `json:"eligible"`
	Candidate string   `json:"candidate_sha256"`
	Policy    string   `json:"policy_sha256"`
	Reasons   []string `json:"reasons"`
}

func Digest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func validDigest(digest string) bool {
	decoded, err := hex.DecodeString(digest)
	return err == nil && len(decoded) == sha256.Size && digest == strings.ToLower(digest)
}

func Parse[T any](data []byte) (T, error) {
	var value T
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&value); err != nil {
		return value, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return value, fmt.Errorf("expected exactly one JSON value")
	}
	return value, nil
}

func (c Candidate) validate() error {
	if strings.TrimSpace(c.RunID) == "" || len(c.Artifacts) == 0 {
		return fmt.Errorf("candidate requires a run ID and artifact digests")
	}
	for name, digest := range c.Artifacts {
		if strings.TrimSpace(name) == "" || !validDigest(digest) {
			return fmt.Errorf("invalid candidate artifact %q", name)
		}
	}
	return nil
}

func (p Policy) keys() (map[string]ed25519.PublicKey, error) {
	if len(p.Required) == 0 {
		return nil, fmt.Errorf("policy requires at least one check")
	}
	keys := make(map[string]ed25519.PublicKey, len(p.Signers))
	for name, encoded := range p.Signers {
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if strings.TrimSpace(name) == "" || err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("invalid public key for signer %q", name)
		}
		keys[name] = raw
	}
	for name, check := range p.Required {
		if strings.TrimSpace(name) == "" || keys[check.Signer] == nil || check.MinVectors < 1 {
			return nil, fmt.Errorf("invalid required check %q", name)
		}
	}
	return keys, nil
}

func payload(statement Statement) []byte {
	// Fixed field order in a versioned domain. Only this typed statement is signed.
	body, _ := json.Marshal(statement)
	return append([]byte("silicon-queue/evidence/v1\x00"), body...)
}

func Sign(statement Statement, key ed25519.PrivateKey) Evidence {
	return Evidence{statement, base64.StdEncoding.EncodeToString(ed25519.Sign(key, payload(statement)))}
}

// Evaluate accepts exactly one attestation per policy check. Every submitted
// attestation must be valid, and missing checks prevent release.
func Evaluate(candidateData, policyData []byte, evidence []Evidence) (Decision, error) {
	result := Decision{Candidate: Digest(candidateData), Policy: Digest(policyData), Reasons: []string{}}
	candidate, err := Parse[Candidate](candidateData)
	if err != nil {
		return result, fmt.Errorf("candidate: %w", err)
	}
	if err := candidate.validate(); err != nil {
		return result, err
	}
	policy, err := Parse[Policy](policyData)
	if err != nil {
		return result, fmt.Errorf("policy: %w", err)
	}
	keys, err := policy.keys()
	if err != nil {
		return result, err
	}

	seen := make(map[string]bool, len(policy.Required))
	for _, record := range evidence {
		s := record.Statement
		requirement, required := policy.Required[s.Check]
		signature, sigErr := base64.StdEncoding.DecodeString(record.Signature)
		var reason string
		switch {
		case !required:
			reason = "unexpected check"
		case seen[s.Check]:
			reason = "duplicate evidence"
		case s.Signer != requirement.Signer:
			reason = "unexpected signer"
		case sigErr != nil || !ed25519.Verify(keys[s.Signer], payload(s), signature):
			reason = "invalid signature"
		case s.Candidate != result.Candidate:
			reason = "candidate mismatch"
		case s.Policy != result.Policy:
			reason = "policy mismatch"
		case !validDigest(s.Log):
			reason = "invalid log digest"
		case !s.Passed:
			reason = "verification failed"
		case s.Vectors < requirement.MinVectors:
			reason = "insufficient verified vectors"
		}
		if reason != "" {
			result.Reasons = append(result.Reasons, fmt.Sprintf("%s: %s", s.Check, reason))
		}
		seen[s.Check] = true
	}
	for check := range policy.Required {
		if !seen[check] {
			result.Reasons = append(result.Reasons, check+": missing evidence")
		}
	}
	sort.Strings(result.Reasons)
	result.Eligible = len(result.Reasons) == 0
	return result, nil
}
