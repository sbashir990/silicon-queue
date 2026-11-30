package queue

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type uncertainStore struct {
	jobs   []Job
	writes []string
}

func (s *uncertainStore) List(context.Context) ([]Job, error) {
	return s.jobs, nil
}

func (s *uncertainStore) Dispatch(_ context.Context, decision Decision) error {
	s.writes = append(s.writes, decision.Name)
	for i := range s.jobs {
		if s.jobs[i].Metadata.Name == decision.Name {
			s.jobs[i].Spec.Suspend = false
			break
		}
	}
	return errors.New("connection closed before response")
}

func TestReconcileStopsAfterUncertainWrite(t *testing.T) {
	store := &uncertainStore{jobs: []Job{
		fixture(t, "first", "sim", 2, 0, true, time.Minute),
		fixture(t, "second", "sim", 1, 0, true, 0),
	}}
	pools := map[string]int{"sim": 3}
	result, err := Reconcile(t.Context(), store, pools, time.Now, 25)
	if err == nil || result.Dispatched != 0 || !reflect.DeepEqual(store.writes, []string{"first"}) {
		t.Fatalf("pass continued after an ambiguous write: %+v, %v", store.writes, err)
	}
	result, _ = Reconcile(t.Context(), store, pools, time.Now, 25)
	if result.Plan.Used["sim"] != 2 || !reflect.DeepEqual(store.writes, []string{"first", "second"}) {
		t.Fatalf("pass failed to recover committed usage: %+v, %+v", result, store.writes)
	}
}
