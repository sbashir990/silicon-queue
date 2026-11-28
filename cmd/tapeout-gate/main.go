// Command tapeout-gate signs and evaluates chip verification attestations.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/sbashir990/silicon-queue/internal/gate"
)

var blocked = errors.New("release blocked")

func keygen(args []string) error {
	flags := flag.NewFlagSet("keygen", flag.ContinueOnError)
	out := flags.String("key", "", "new private key file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *out == "" || flags.NArg() != 0 {
		return fmt.Errorf("usage: tapeout-gate keygen -key <new file>")
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.WriteString(base64.StdEncoding.EncodeToString(private.Seed()))
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	_, err = fmt.Println(base64.StdEncoding.EncodeToString(public))
	return err
}

func sign(args []string) error {
	flags := flag.NewFlagSet("sign", flag.ContinueOnError)
	key := flags.String("key", "", "private key file")
	candidate := flags.String("candidate", "", "candidate manifest")
	policy := flags.String("policy", "", "verification policy")
	log := flags.String("log", "", "raw verifier log")
	check := flags.String("check", "", "check ID")
	signer := flags.String("signer", "", "policy signer ID")
	passed := flags.Bool("passed", false, "verification passed")
	vectors := flags.Int("vectors", 0, "number of verified vectors")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *check == "" || *signer == "" || *vectors < 0 || flags.NArg() != 0 {
		return fmt.Errorf("sign requires a check, a signer and a nonnegative vector count")
	}
	seed, err := os.ReadFile(*key)
	if err != nil {
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(string(seed))
	if err != nil || len(raw) != ed25519.SeedSize {
		return fmt.Errorf("invalid private key")
	}
	candidateData, err := os.ReadFile(*candidate)
	if err != nil {
		return err
	}
	policyData, err := os.ReadFile(*policy)
	if err != nil {
		return err
	}
	logData, err := os.ReadFile(*log)
	if err != nil {
		return err
	}
	statement := gate.Statement{
		Candidate: gate.Digest(candidateData), Policy: gate.Digest(policyData),
		Check: *check, Signer: *signer, Passed: *passed, Vectors: *vectors, Log: gate.Digest(logData),
	}
	return json.NewEncoder(os.Stdout).Encode(gate.Sign(statement, ed25519.NewKeyFromSeed(raw)))
}

func evaluate(args []string) error {
	flags := flag.NewFlagSet("evaluate", flag.ContinueOnError)
	candidate := flags.String("candidate", "", "candidate manifest")
	policy := flags.String("policy", "", "verification policy")
	if err := flags.Parse(args); err != nil {
		return err
	}
	candidateData, err := os.ReadFile(*candidate)
	if err != nil {
		return err
	}
	policyData, err := os.ReadFile(*policy)
	if err != nil {
		return err
	}
	var records []gate.Evidence
	for _, path := range flags.Args() {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		record, err := gate.Parse[gate.Evidence](data)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		records = append(records, record)
	}
	result, err := gate.Evaluate(candidateData, policyData, records)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(result); err != nil {
		return err
	}
	if !result.Eligible {
		return blocked
	}
	return nil
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: tapeout-gate <keygen|sign|evaluate> [flags]")
	}
	switch args[0] {
	case "keygen":
		return keygen(args[1:])
	case "sign":
		return sign(args[1:])
	case "evaluate":
		return evaluate(args[1:])
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, blocked) {
			os.Exit(3)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
