package queue

import (
	"testing"
	"time"
)

func TestPackingFillsLicenseGapAndKeepsHead(t *testing.T) {
	now := time.Unix(10000, 0)
	jobs := []Job{
		fixture(t, "01-head", "sim", 1, 10, true, 0),
		fixture(t, "02-fifo", "sim", 6, 10, true, 0),
		fixture(t, "03-pair", "sim", 5, 10, true, 0),
		fixture(t, "04-pair", "sim", 4, 10, true, 0),
	}
	pools := map[string]int{"sim": 10}
	baseline := schedule(jobs, pools, now, false)
	packed := Schedule(jobs, pools, now)
	total := func(plan Plan) int {
		used := 0
		for _, decision := range plan.Decisions {
			if decision.Reason == "dispatch" {
				used += decision.Tokens
			}
		}
		return used
	}
	if total(baseline) != 7 || total(packed) != 10 ||
		packed.Decisions[0].Name != "01-head" || packed.Decisions[0].Reason != "dispatch" ||
		packed.PackingWindowGain["sim"] != 3 {
		t.Fatalf("FIFO: %+v; packed: %+v", baseline, packed)
	}
	t.Run("aged jobs retain FIFO", func(t *testing.T) {
		aged := Schedule(jobs, pools, now.Add(100*time.Minute))
		if len(aged.PackingWindowGain) != 0 || total(aged) != 7 {
			t.Fatalf("packing bypassed aged jobs: %+v", aged)
		}
	})
	t.Run("queued bundles retain the original policy", func(t *testing.T) {
		bundle := fixture(t, "bundle", "sim", 1, 0, true, 0)
		bundle.Metadata.Annotations = map[string]string{prefix + "licenses": `{"sim":1,"formal":1}`}
		plan := Schedule(append(jobs, bundle), map[string]int{"sim": 10, "formal": 1}, now)
		if len(plan.PackingWindowGain) != 0 {
			t.Fatalf("packing interfered with bundled admission: %+v", plan)
		}
	})
}

func BenchmarkLicensePacking(b *testing.B) {
	now := time.Unix(10000, 0)
	jobs := []Job{
		fixture(b, "01-head", "sim", 1, 10, true, 0),
		fixture(b, "02-fifo", "sim", 6, 10, true, 0),
		fixture(b, "03-pair", "sim", 5, 10, true, 0),
		fixture(b, "04-pair", "sim", 4, 10, true, 0),
	}
	pools := map[string]int{"sim": 10}
	for _, mode := range []struct {
		name string
		pack bool
	}{{"FIFO", false}, {"ExactFill", true}} {
		b.Run(mode.name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				schedule(jobs, pools, now, mode.pack)
			}
		})
	}
}
