package queue

import (
	"context"
	"fmt"
	"time"
)

// JobStore is the Kubernetes API boundary for a reconciliation pass.
type JobStore interface {
	List(context.Context) ([]Job, error)
	Dispatch(context.Context, Decision) error
}

type ReconcileResult struct {
	Plan       Plan
	ObservedAt time.Time
	Dispatched int
}

// Reconcile stops after any failed write, including a timeout for a write the
// API server may have committed. The next pass reconstructs usage from Jobs.
func Reconcile(ctx context.Context, store JobStore, pools map[string]int, now func() time.Time, limit int) (ReconcileResult, error) {
	jobs, err := store.List(ctx)
	if err != nil {
		return ReconcileResult{}, fmt.Errorf("list jobs: %w", err)
	}
	result := ReconcileResult{ObservedAt: now()}
	result.Plan = Schedule(jobs, pools, result.ObservedAt)
	for _, decision := range result.Plan.Decisions {
		if result.Dispatched >= limit {
			break
		}
		if decision.Reason != "dispatch" {
			continue
		}
		if err := store.Dispatch(ctx, decision); err != nil {
			return result, fmt.Errorf("admit %s: %w", decision.Name, err)
		}
		result.Dispatched++
	}
	return result, nil
}
