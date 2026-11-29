// Command impact-plan runs or reuses verification shards based on the actual
// expanded HDL and an authenticated cache of prior simulator results.
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/sbashir990/silicon-queue/internal/gate"
	"github.com/sbashir990/silicon-queue/internal/impact"
)

type shard struct {
	Name    string
	Sources []string
	Vectors int
}

type tools struct {
	compiler, runtime, compilerID, runtimeID string
}

type result struct {
	Shard, Fingerprint, Action, Reason string
	Failure                            string `json:"Failure,omitempty"`
	PreprocessMicroseconds             int64
	CompileAndSimulateMicroseconds     int64 `json:"CompileAndSimulateMicroseconds,omitempty"`
	Passed                             bool
}

type report struct {
	Eligible    bool
	Ran, Reused int
	Results     []result
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
var rejected = errors.New("candidate failed verification")

func (s shard) validate() error {
	if !identifier.MatchString(s.Name) || s.Vectors < 1 || len(s.Sources) == 0 {
		return fmt.Errorf("invalid shard %q", s.Name)
	}
	for _, file := range s.Sources {
		if !filepath.IsLocal(file) || strings.HasPrefix(file, "-") || filepath.Ext(file) != ".v" {
			return fmt.Errorf("invalid HDL source %q in %s", file, s.Name)
		}
	}
	return nil
}

func command(ctx context.Context, dir, executable string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	return cmd.CombinedOutput()
}

func identify(ctx context.Context, name string) (string, string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", "", err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	version, err := command(ctx, "", path, "-V")
	if err != nil {
		return "", "", fmt.Errorf("%s version: %w: %s", name, err, version)
	}
	return path, gate.Digest([]byte(gate.Digest(data) + gate.Digest(version))), nil
}

func verify(ctx context.Context, root, scratch, cache string, s shard, t tools, key ed25519.PrivateKey, mode string) (result, error) {
	dir, err := os.MkdirTemp(scratch, s.Name+"-")
	if err != nil {
		return result{}, err
	}
	preprocessStarted := time.Now()
	expanded := filepath.Join(dir, "expanded.v")
	args := append([]string{"-g2012", "-I", ".", "-E", "-o", expanded}, s.Sources...)
	if output, err := command(ctx, root, t.compiler, args...); err != nil {
		return result{}, fmt.Errorf("%s preprocess: %w: %s", s.Name, err, output)
	}
	source, err := os.ReadFile(expanded)
	if err != nil {
		return result{}, err
	}
	inputs := impact.Inputs{
		Shard: s.Name, Source: gate.Digest(source), Compiler: t.compilerID, Runtime: t.runtimeID, Vectors: s.Vectors,
	}
	decision := result{
		Shard: s.Name, Fingerprint: inputs.Fingerprint(), Action: "run",
		Reason: "full verification requested", PreprocessMicroseconds: time.Since(preprocessStarted).Microseconds(),
	}
	if mode != "full" {
		_, miss, err := impact.Load(cache, inputs, key.Public().(ed25519.PublicKey))
		if err != nil {
			return result{}, err
		}
		switch {
		case miss != "":
			decision.Reason = miss
		case mode == "audit":
			decision.Action, decision.Reason = "audit", "rechecking reusable signed evidence"
		default:
			decision.Action, decision.Reason, decision.Passed = "reuse", "exact simulator inputs and valid signed evidence", true
			return decision, nil
		}
	}
	executionStarted := time.Now()
	program := filepath.Join(dir, "simulation.vvp")
	// Build the exact preprocessed bytes that were fingerprinted. Use an
	// isolated directory for simulation so fixture-relative files cannot be
	// supplied silently via the candidate directory.
	if output, err := command(ctx, dir, t.compiler, "-g2012", "-s", "verification", "-o", program, expanded); err != nil {
		return result{}, fmt.Errorf("%s compile: %w: %s", s.Name, err, output)
	}
	log, simErr := command(ctx, dir, t.runtime, program)
	decision.CompileAndSimulateMicroseconds = time.Since(executionStarted).Microseconds()
	if ctx.Err() != nil {
		return result{}, ctx.Err()
	}
	marker := fmt.Sprintf("PASS: %d vectors", s.Vectors)
	decision.Passed = simErr == nil && slices.Contains(strings.Split(string(log), "\n"), marker)
	if !decision.Passed {
		decision.Failure = strings.TrimSpace(string(log))
		if decision.Failure == "" {
			decision.Failure = "simulation failed or expected PASS marker was missing"
		}
		if decision.Action == "audit" {
			decision.Failure = "cached pass disagreed with fresh simulation: " + decision.Failure
		}
		return decision, impact.Remove(cache, inputs)
	}
	return decision, impact.Save(cache, inputs, string(log), key)
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("impact-plan", flag.ContinueOnError)
	root := flags.String("root", "", "trusted candidate HDL directory")
	plan := flags.String("plan", "", "shard plan JSON")
	cache := flags.String("cache", "", "verification evidence directory")
	keyPath := flags.String("key", "", "private key generated by tapeout-gate keygen")
	mode := flags.String("mode", "reuse", "reuse, full, or audit")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *root == "" || *plan == "" || *cache == "" || *keyPath == "" || flags.NArg() != 0 ||
		!slices.Contains([]string{"reuse", "full", "audit"}, *mode) {
		return fmt.Errorf("provide -root, -plan, -cache, -key, and a valid -mode")
	}
	data, err := os.ReadFile(*plan)
	if err != nil {
		return err
	}
	shards, err := gate.Parse[[]shard](data)
	if err != nil {
		return err
	}
	if len(shards) == 0 {
		return fmt.Errorf("verification requires at least one shard")
	}
	seen := make(map[string]bool)
	for _, s := range shards {
		if err := s.validate(); err != nil {
			return err
		}
		if seen[s.Name] {
			return fmt.Errorf("duplicate shard %q", s.Name)
		}
		seen[s.Name] = true
	}
	seed, err := os.ReadFile(*keyPath)
	if err != nil {
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(string(seed))
	if err != nil || len(raw) != ed25519.SeedSize {
		return fmt.Errorf("invalid private key")
	}
	key := ed25519.NewKeyFromSeed(raw)
	if err := os.MkdirAll(*cache, 0700); err != nil {
		return err
	}
	scratch, err := os.MkdirTemp("", "silicon-impact-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	var t tools
	t.compiler, t.compilerID, err = identify(ctx, "iverilog")
	if err != nil {
		return err
	}
	t.runtime, t.runtimeID, err = identify(ctx, "vvp")
	if err != nil {
		return err
	}
	output := report{Eligible: true}
	for _, s := range shards {
		decision, err := verify(ctx, *root, scratch, *cache, s, t, key, *mode)
		if err != nil {
			return err
		}
		output.Results = append(output.Results, decision)
		if decision.Action == "reuse" {
			output.Reused++
		} else {
			output.Ran++
		}
		output.Eligible = output.Eligible && decision.Passed
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(output); err != nil {
		return err
	}
	if !output.Eligible {
		return rejected
	}
	return nil
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		if errors.Is(err, rejected) {
			os.Exit(3)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
