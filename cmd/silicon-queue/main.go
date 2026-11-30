package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/sbashir990/silicon-queue/internal/queue"
)

func run(ctx context.Context) error {
	interval := flag.Duration("interval", 2*time.Second, "reconciliation interval")
	listen := flag.String("listen", ":8080", "observability address")
	maxDispatch := flag.Int("max-dispatch", 25, "maximum successful admissions per pass")
	flag.Parse()
	var pools map[string]int
	if err := json.Unmarshal([]byte(os.Getenv("LICENSE_POOLS")), &pools); err != nil || len(pools) == 0 {
		return fmt.Errorf("LICENSE_POOLS must be a nonempty JSON object")
	}
	for pool, count := range pools {
		if pool == "" || count < 1 || count > 1000000 {
			return fmt.Errorf("invalid license pool %q", pool)
		}
	}
	if *maxDispatch <= 0 {
		return fmt.Errorf("max-dispatch must be positive")
	}
	if *interval <= 0 {
		return fmt.Errorf("interval must be positive")
	}
	client, err := queue.InClusterClient()
	if err != nil {
		return err
	}
	type snapshot struct {
		Plan       queue.Plan
		ObservedAt time.Time
	}
	var observed atomic.Pointer[snapshot]
	var admissions, successful, failed atomic.Uint64
	var lastSuccess atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		last := lastSuccess.Load()
		if last == 0 || time.Since(time.Unix(last, 0)) > max(30*time.Second, 3*(*interval)) {
			http.Error(w, "Kubernetes snapshot unavailable or stale", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /queue", func(w http.ResponseWriter, _ *http.Request) {
		last := observed.Load()
		if last == nil {
			http.Error(w, "waiting for Kubernetes snapshot", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			ObservedAt time.Time
			Capacity   map[string]int
			queue.Plan
		}{last.ObservedAt, pools, last.Plan})
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		fmt.Fprintf(w, "# TYPE silicon_queue_reconciliations_total counter\nsilicon_queue_reconciliations_total{outcome=\"success\"} %d\nsilicon_queue_reconciliations_total{outcome=\"error\"} %d\n", successful.Load(), failed.Load())
		fmt.Fprintf(w, "# TYPE silicon_queue_admissions_total counter\nsilicon_queue_admissions_total %d\n", admissions.Load())
		fmt.Fprintf(w, "# TYPE silicon_queue_last_success_timestamp_seconds gauge\nsilicon_queue_last_success_timestamp_seconds %d\n", lastSuccess.Load())
		last := observed.Load()
		if last == nil {
			return
		}
		fmt.Fprintln(w, "# TYPE silicon_queue_license_capacity gauge\n# TYPE silicon_queue_license_reserved gauge")
		for pool, capacity := range pools {
			fmt.Fprintf(w, "silicon_queue_license_capacity{feature=%q} %d\nsilicon_queue_license_reserved{feature=%q} %d\n", pool, capacity, pool, last.Plan.Used[pool])
		}
		fmt.Fprintf(w, "# TYPE silicon_queue_waiting_jobs gauge\nsilicon_queue_waiting_jobs %d\n", len(last.Plan.Decisions))
		var oldest time.Duration
		for _, decision := range last.Plan.Decisions {
			oldest = max(oldest, last.ObservedAt.Sub(decision.Created))
		}
		fmt.Fprintf(w, "# TYPE silicon_queue_oldest_wait_seconds gauge\nsilicon_queue_oldest_wait_seconds %.0f\n", oldest.Seconds())
		fmt.Fprintf(w, "# TYPE silicon_queue_reservations_invalid gauge\nsilicon_queue_reservations_invalid %d\n", map[bool]int{true: 1}[last.Plan.Blocked])
	})
	server := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- server.ListenAndServe()
		cancel()
	}()
	defer func() {
		shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
		}
	}()

	reconcile := func() {
		cycle, stop := context.WithTimeout(ctx, 25*time.Second)
		defer stop()
		result, err := queue.Reconcile(cycle, client, pools, time.Now, *maxDispatch)
		if !result.ObservedAt.IsZero() {
			observed.Store(&snapshot{Plan: result.Plan, ObservedAt: result.ObservedAt})
		}
		admissions.Add(uint64(result.Dispatched))
		if result.Dispatched > 0 {
			slog.Info("jobs admitted", "count", result.Dispatched)
		}
		if err != nil {
			failed.Add(1)
			slog.Warn("reconciliation failed", "error", err)
			return
		}
		successful.Add(1)
		if !result.Plan.Blocked {
			lastSuccess.Store(time.Now().Unix())
		}
	}
	ticker := time.NewTicker(*interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		reconcile()
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	select {
	case err := <-serverErr:
		return err
	default:
		return nil
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("scheduler stopped", "error", err)
		os.Exit(1)
	}
}
