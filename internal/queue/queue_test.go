package queue

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func fixture(t testing.TB, name, pool string, tokens, priority int, suspended bool, age time.Duration) Job {
	t.Helper()
	var job Job
	raw := fmt.Sprintf(`{"metadata":{"name":%q,"resourceVersion":"42","annotations":{"silicon-queue.io/pool":%q,"silicon-queue.io/tokens":%q,"silicon-queue.io/priority":%q}},"spec":{"suspend":%t}}`, name, pool, fmt.Sprint(tokens), fmt.Sprint(priority), suspended)
	if err := json.Unmarshal([]byte(raw), &job); err != nil {
		t.Fatal(err)
	}
	job.Metadata.CreationTimestamp = time.Unix(10000, 0).Add(-age)
	return job
}

func TestDispatchPolicy(t *testing.T) {
	now := time.Unix(10000, 0)
	pools := map[string]int{"sim": 3, "lint": 1}
	for _, test := range []struct {
		name        string
		age         time.Duration
		smallReason string
	}{
		{"backfill", time.Minute, "dispatch"},
		{"drain", 100 * time.Minute, "waiting behind an aged job"},
	} {
		t.Run(test.name, func(t *testing.T) {
			jobs := []Job{
				fixture(t, "active", "sim", 2, 0, false, 0),
				fixture(t, "large", "sim", 3, 20, true, test.age),
				fixture(t, "small", "sim", 1, 0, true, 0),
				fixture(t, "independent", "lint", 1, 0, true, 0),
			}
			plan := Schedule(jobs, pools, now)
			got := map[string]string{}
			for _, decision := range plan.Decisions {
				got[decision.Name] = decision.Reason
			}
			if plan.Used["sim"] != 2 || got["large"] != "insufficient free licenses" ||
				got["small"] != test.smallReason || got["independent"] != "dispatch" {
				t.Fatalf("unexpected plan: %+v", plan)
			}
		})
	}
}

func TestFailedJobReleasesLicense(t *testing.T) {
	now := time.Unix(10000, 0)
	active := fixture(t, "active", "sim", 1, 0, false, 0)
	queued := fixture(t, "queued", "sim", 1, 0, true, 0)
	if err := json.Unmarshal([]byte(`{"status":{"conditions":[{"type":"FailureTarget","status":"True"}]}}`), &active); err != nil {
		t.Fatal(err)
	}
	pools := map[string]int{"sim": 1}
	if got := Schedule([]Job{active, queued}, pools, now); got.Decisions[0].Reason == "dispatch" {
		t.Fatalf("released before terminal condition: %+v", got)
	}
	active.Status.Conditions[0].Type = "Failed"
	if got := Schedule([]Job{active, queued}, pools, now); got.Decisions[0].Reason != "dispatch" {
		t.Fatalf("failed to release terminal reservation: %+v", got)
	}
}

func TestInvalidActiveReservationHaltsDispatch(t *testing.T) {
	jobs := []Job{fixture(t, "active", "sim", 0, 0, false, 0), fixture(t, "queued", "sim", 1, 0, true, 0)}
	got := Schedule(jobs, map[string]int{"sim": 1}, time.Unix(10000, 0))
	if !got.Blocked || got.Decisions[0].Reason == "dispatch" {
		t.Fatalf("unsafe dispatch: %+v", got)
	}
}

func BenchmarkSchedule10K(b *testing.B) {
	jobs := make([]Job, 10000)
	for i := range jobs {
		jobs[i] = fixture(b, fmt.Sprint(i), "sim", 1+i%4, i%100, i%10 != 0, time.Duration(i%60)*time.Minute)
	}
	pools := map[string]int{"sim": 3000}
	now := time.Unix(10000, 0)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		Schedule(jobs, pools, now)
	}
}

func TestBundleDrainsAndReleasesAcrossFeatures(t *testing.T) {
	now := time.Unix(10000, 0)
	pools := map[string]int{"sim": 2, "formal": 1, "lint": 1}
	active := fixture(t, "active", "sim", 1, 0, false, 0)
	bundle := fixture(t, "bundle", "", 0, 100, true, time.Minute)
	bundle.Metadata.Annotations = map[string]string{
		prefix + "licenses": `{"sim":2,"formal":1}`,
		prefix + "priority": "100",
	}
	formal := fixture(t, "formal", "formal", 1, 0, true, 0)
	lint := fixture(t, "lint", "lint", 1, 0, true, 0)
	jobs := []Job{active, bundle, formal, lint}
	plan := Schedule(jobs, pools, now)
	if plan.Decisions[0].Reason != "insufficient free licenses" ||
		plan.Decisions[1].Reason != "waiting behind an aged job" ||
		plan.Decisions[2].Reason != "dispatch" {
		t.Fatalf("unexpected drain: %+v", plan)
	}
	jobs = jobs[1:]
	plan = Schedule(jobs, pools, now)
	if plan.Decisions[0].Reason != "dispatch" || plan.Decisions[1].Reason != "insufficient free licenses" {
		t.Fatalf("bundle did not consume both features: %+v", plan)
	}
	jobs[0].Spec.Suspend = false
	plan = Schedule(jobs, pools, now)
	if plan.Used["sim"] != 2 || plan.Used["formal"] != 1 {
		t.Fatalf("active bundle usage was lost: %+v", plan)
	}
}
