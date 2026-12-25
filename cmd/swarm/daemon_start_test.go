package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// daemonReadyDelay makes a test daemon slow to signal ready, as it is on a
// machine under load (BUG-191). Only serial tests set it (t.Setenv forbids
// t.Parallel in the daemon tests), and they restore it.
var daemonReadyDelay time.Duration

// startBudget is how long a test may wait for a daemon to come up: what is left
// of the test binary's deadline less a margin, so a hung start fails the test
// with a message instead of the binary's panic; two minutes with no deadline.
// Never a fixed few seconds: under a loaded machine a daemon takes longer.
func startBudget(t *testing.T) time.Duration {
	if dl, ok := t.Deadline(); ok {
		if b := time.Until(dl) - 15*time.Second; b > 0 {
			return b
		}
	}
	return 2 * time.Minute
}

// awaitReady waits for the daemon to signal ready, for serve to exit (failing at
// once with its error rather than waiting out the budget and blaming startup),
// or for the budget to run out.
func awaitReady(ready <-chan string, done <-chan error, budget time.Duration) (string, error) {
	select {
	case addr := <-ready:
		return addr, nil
	case err := <-done:
		if err == nil {
			err = errors.New("returned without an error")
		}
		return "", fmt.Errorf("serve exited before it was ready: %w", err)
	case <-time.After(budget):
		return "", fmt.Errorf("the daemon did not come up within %v", budget)
	}
}

// startServe runs serve(cfg) in a goroutine and returns its address once it is
// ready, plus an idempotent stop that checks serve returned cleanly. cfg.Ready
// is set here. Every test that starts a real daemon goes through it.
func startServe(t *testing.T, cfg daemonConfig) (addr string, stop func()) {
	t.Helper()
	ready := make(chan string, 1)
	done := make(chan error, 1)
	cfg.Ready = func(a string) {
		time.Sleep(daemonReadyDelay)
		ready <- a
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { done <- serve(ctx, cfg) }()
	addr, err := awaitReady(ready, done, startBudget(t))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve returned %v", err)
			}
		case <-time.After(7 * time.Second):
			t.Error("daemon did not stop")
		}
	}
	t.Cleanup(stop)
	return addr, stop
}

// A daemon that takes longer than the old fixed 5 s to signal ready is still a
// daemon that came up: the start helper waits on ready, not on a clock.
func TestDevDaemonStartsWhenReadyIsSlow(t *testing.T) {
	daemonReadyDelay = 6 * time.Second
	t.Cleanup(func() { daemonReadyDelay = 0 })
	srv, _ := devDaemon(t)
	resp, err := http.Get(srv.URL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

// serve failing early fails the start at once with serve's own error, not after
// the whole budget with "did not come up".
func TestAwaitReadyFailsAtOnceWhenServeExits(t *testing.T) {
	t.Parallel()
	done := make(chan error, 1)
	done <- errors.New("bind: address already in use")
	start := time.Now()
	_, err := awaitReady(make(chan string), done, time.Minute)
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("awaitReady = %v after %v, want serve's error at once", err, time.Since(start))
	}
	if got := err.Error(); got != "serve exited before it was ready: bind: address already in use" {
		t.Fatalf("error = %q, want it to name serve's error", got)
	}
}

func TestAwaitReadyReturnsTheAddressOnceReadyAndTimesOutOtherwise(t *testing.T) {
	t.Parallel()
	ready := make(chan string, 1)
	ready <- "127.0.0.1:1234"
	if addr, err := awaitReady(ready, make(chan error), time.Minute); err != nil || addr != "127.0.0.1:1234" {
		t.Fatalf("awaitReady = %q, %v", addr, err)
	}
	if _, err := awaitReady(make(chan string), make(chan error), 20*time.Millisecond); err == nil {
		t.Fatal("a daemon that never signals ready must fail the start")
	}
}
