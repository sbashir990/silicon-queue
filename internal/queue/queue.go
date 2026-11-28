// Package queue plans license-aware dispatch for suspended Kubernetes Jobs.
package queue

import (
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

type Decision struct {
	Name, Version, Pool, Reason string
	Tokens, Score               int
	Created                     time.Time
}

type Plan struct {
	Used      map[string]int
	Decisions []Decision
	Blocked   bool
}

// Schedule reserves capacity for all nonterminal, unsuspended Jobs, including
// Jobs whose Pods are pending or still terminating. Decisions carry the object
// version from the snapshot so dispatch can use a conditional write.
func Schedule(jobs []Job, pools map[string]int, now time.Time) Plan {
	plan := Plan{Used: make(map[string]int), Decisions: make([]Decision, 0, len(jobs))}
	candidates := make([]Decision, 0, len(jobs))
	for _, job := range jobs {
		if job.terminal() {
			continue
		}
		pool, tokens, err := job.allocation(pools)
		if !job.Spec.Suspend {
			if err != nil {
				plan.Blocked = true
			} else if tokens > pools[pool]-plan.Used[pool] {
				// Saturate above capacity, retaining the oversubscribed signal.
				plan.Used[pool] = pools[pool] + 1
			} else {
				plan.Used[pool] += tokens
			}
			continue
		}
		if job.Metadata.DeletionTimestamp != nil {
			continue
		}
		decision := Decision{
			Name: job.Metadata.Name, Version: job.Metadata.ResourceVersion,
			Pool: pool, Tokens: tokens, Created: job.Metadata.CreationTimestamp,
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
		case tokens > pools[pool]:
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
	for _, decision := range candidates {
		switch {
		case plan.Blocked:
			decision.Reason = "invalid reservation on an active job"
		case draining[decision.Pool]:
			decision.Reason = "waiting behind an aged job"
		case decision.Tokens <= pools[decision.Pool]-reserved[decision.Pool]:
			decision.Reason = "dispatch"
			reserved[decision.Pool] += decision.Tokens
		default:
			decision.Reason = "insufficient free licenses"
			// Backfill small jobs until the first blocked job reaches the cap.
			// Then allow its pool to drain so large requests can make progress.
			draining[decision.Pool] = decision.Score == maxPriority
		}
		plan.Decisions = append(plan.Decisions, decision)
	}
	return plan
}
