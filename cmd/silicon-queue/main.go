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
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		last := observed.Load()
		if last == nil || time.Since(last.ObservedAt) > max(30*time.Second, 3*(*interval)) {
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
	server := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- server.ListenAndServe()
		cancel()
	}()
	defer server.Close()

	reconcile := func() {
		cycle, stop := context.WithTimeout(ctx, 25*time.Second)
		defer stop()
		jobs, err := client.List(cycle)
		if err != nil {
			slog.Warn("list failed", "error", err)
			return
		}
		now := time.Now()
		plan := queue.Schedule(jobs, pools, now)
		observed.Store(&snapshot{Plan: plan, ObservedAt: now})
		for _, decision := range plan.Decisions {
			if decision.Reason != "dispatch" {
				continue
			}
			if err := client.Dispatch(cycle, decision); err != nil {
				slog.Warn("dispatch interrupted; capacity will be recalculated", "job", decision.Name, "error", err)
				return
			}
			slog.Info("job dispatched", "job", decision.Name, "pool", decision.Pool, "tokens", decision.Tokens)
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
