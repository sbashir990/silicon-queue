// Package queue plans license-aware dispatch for suspended Kubernetes Jobs.
package queue

import (
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"time"
)

const (
	Selector      = "silicon-queue.io/managed=true"
	prefix        = "silicon-queue.io/"
	maxPriority   = 100
	agingInterval = time.Minute
)

type Job struct {
	Metadata struct {
		Name              string
		ResourceVersion   string
		CreationTimestamp time.Time
		Annotations       map[string]string
		DeletionTimestamp *time.Time
	}
	Spec struct {
		Suspend bool
	}
	Status struct {
		Conditions []struct{ Type, Status string }
	}
}

func (j Job) terminal() bool {
	for _, condition := range j.Status.Conditions {
		if condition.Status == "True" && (condition.Type == "Complete" || condition.Type == "Failed") {
			return true
		}
	}
	return false
}

func (j Job) allocation(pools map[string]int) (string, int, error) {
	pool := j.Metadata.Annotations[prefix+"pool"]
	if _, ok := pools[pool]; !ok {
		return "", 0, fmt.Errorf("unknown license pool %q", pool)
	}
	tokens, err := strconv.Atoi(j.Metadata.Annotations[prefix+"tokens"])
	if err != nil || tokens < 1 {
		return "", 0, fmt.Errorf("tokens must be a positive integer")
	}
	return pool, tokens, nil
}

// requirements accepts the legacy single-feature annotations or a feature bundle.
func (j Job) requirements(pools map[string]int) (map[string]int, string, int, error) {
	annotations := j.Metadata.Annotations
	raw, bundled := annotations[prefix+"licenses"]
	if !bundled {
		pool, tokens, err := j.allocation(pools)
		if err != nil {
			return nil, pool, tokens, err
		}
		return nil, pool, tokens, nil
	}
	_, hasPool := annotations[prefix+"pool"]
	_, hasTokens := annotations[prefix+"tokens"]
	if hasPool || hasTokens {
		return nil, "", 0, fmt.Errorf("license bundle cannot be combined with pool or tokens")
	}
	var requested map[string]int
	if err := json.Unmarshal([]byte(raw), &requested); err != nil || len(requested) == 0 {
		return nil, "", 0, fmt.Errorf("licenses must be a nonempty JSON object of integer token counts")
	}
	for feature, tokens := range requested {
		if _, ok := pools[feature]; !ok || tokens < 1 {
			return nil, "", 0, fmt.Errorf("license bundle contains an unknown feature or invalid count")
		}
	}
	return requested, "", 0, nil
}

type Decision struct {
	Name, Version, Pool, Reason string
	Tokens, Score               int
	Created                     time.Time
	Licenses                    map[string]int
}

func (d Decision) features(yield func(string, int) bool) {
	if d.Licenses == nil {
		yield(d.Pool, d.Tokens)
		return
	}
	for feature, tokens := range d.Licenses {
		if !yield(feature, tokens) {
			return
		}
	}
}

func (d Decision) fits(used, pools map[string]int) bool {
	for feature, tokens := range d.features {
		if tokens > pools[feature]-used[feature] {
			return false
		}
	}
	return true
}

type Plan struct {
	Used              map[string]int
	Decisions         []Decision
	Blocked           bool
	PackingWindowGain map[string]int `json:",omitempty"`
}

// Schedule reserves capacity for all nonterminal, unsuspended Jobs, including
// Jobs whose Pods are pending or still terminating. Decisions carry the object
// version from the snapshot so dispatch can use a conditional write.
func Schedule(jobs []Job, pools map[string]int, now time.Time) Plan {
	return schedule(jobs, pools, now, true)
}

func schedule(jobs []Job, pools map[string]int, now time.Time, pack bool) Plan {
	plan := Plan{Used: make(map[string]int), Decisions: make([]Decision, 0, len(jobs))}
	candidates := make([]Decision, 0, len(jobs))
	for _, job := range jobs {
		if job.terminal() {
			continue
		}
		request, pool, tokens, err := job.requirements(pools)
		decision := Decision{
			Name: job.Metadata.Name, Version: job.Metadata.ResourceVersion,
			Pool: pool, Tokens: tokens, Licenses: request, Created: job.Metadata.CreationTimestamp,
		}
		if !job.Spec.Suspend {
			if err != nil {
				plan.Blocked = true
				continue
			}
			for feature, count := range decision.features {
				if count > pools[feature]-plan.Used[feature] {
					// Saturate above capacity, retaining the oversubscribed signal.
					plan.Used[feature] = pools[feature] + 1
				} else {
					plan.Used[feature] += count
				}
			}
			continue
		}
		if job.Metadata.DeletionTimestamp != nil {
			continue
		}
		priority := 0
		if raw := job.Metadata.Annotations[prefix+"priority"]; raw != "" {
			parsed, parseErr := strconv.Atoi(raw)
			if parseErr != nil || parsed < 0 || parsed > maxPriority {
				err = fmt.Errorf("priority must be between 0 and %d", maxPriority)
			} else {
				priority = parsed
			}
		}
		switch {
		case err != nil:
			decision.Reason = err.Error()
		case !decision.fits(nil, pools):
			decision.Reason = "request exceeds pool capacity"
		default:
			age := max(0, int(now.Sub(decision.Created)/agingInterval))
			decision.Score = min(maxPriority, priority+age)
			candidates = append(candidates, decision)
			continue
		}
		plan.Decisions = append(plan.Decisions, decision)
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if !a.Created.Equal(b.Created) {
			return a.Created.Before(b.Created)
		}
		return a.Name < b.Name
	})
	reserved := maps.Clone(plan.Used)
	draining := make(map[string]bool)
	// Leave features shared with queued bundles to the original policy.
	bundleFeatures := make(map[string]bool)
	if pack {
		for _, decision := range candidates {
			for feature := range decision.Licenses {
				bundleFeatures[feature] = true
			}
		}
	}
	for i := 0; i < len(candidates); i++ {
		decision := candidates[i]
		if pack && !plan.Blocked && decision.Score < maxPriority && decision.Licenses == nil &&
			!bundleFeatures[decision.Pool] && !draining[decision.Pool] && decision.fits(reserved, pools) {
			end := i + 1
			for end < min(i+packingWindow, len(candidates)) {
				next := candidates[end]
				if next.Score != decision.Score || next.Pool != decision.Pool || next.Licenses != nil {
					break
				}
				end++
			}
			// Pin the first Job. Look ahead only among its equal-priority peers.
			peers := candidates[i+1 : end]
			selected, gain := packPeers(peers, pools[decision.Pool]-reserved[decision.Pool]-decision.Tokens)
			if gain > 0 {
				if plan.PackingWindowGain == nil {
					plan.PackingWindowGain = make(map[string]int)
				}
				plan.PackingWindowGain[decision.Pool] += gain
				for index, peer := range peers {
					if selected&(1<<index) == 0 {
						continue
					}
					peers[index].Reason = "dispatch"
					reserved[peer.Pool] += peer.Tokens
				}
				decision.Reason = "dispatch"
				reserved[decision.Pool] += decision.Tokens
				plan.Decisions = append(plan.Decisions, decision)
				for _, peer := range peers {
					if peer.Reason == "dispatch" {
						plan.Decisions = append(plan.Decisions, peer)
					}
				}
				for _, peer := range peers {
					if peer.Reason != "dispatch" {
						peer.Reason = "deferred by license packing"
						plan.Decisions = append(plan.Decisions, peer)
					}
				}
				i = end - 1
				continue
			}
		}
		behindAgedJob := false
		for feature := range decision.features {
			behindAgedJob = behindAgedJob || draining[feature]
		}
		switch {
		case plan.Blocked:
			decision.Reason = "invalid reservation on an active job"
		case behindAgedJob:
			decision.Reason = "waiting behind an aged job"
		case decision.fits(reserved, pools):
			decision.Reason = "dispatch"
			for feature, tokens := range decision.features {
				reserved[feature] += tokens
			}
		default:
			decision.Reason = "insufficient free licenses"
			// Drain every feature needed by the aged job so they become free together.
			if decision.Score == maxPriority {
				for feature := range decision.features {
					draining[feature] = true
				}
			}
		}
		plan.Decisions = append(plan.Decisions, decision)
	}
	return plan
}
