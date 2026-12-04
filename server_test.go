package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func startServer(t *testing.T, m *Manager, shutdownTimeout time.Duration) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errCh := make(chan error, 1)
	go func() { errCh <- serve(ctx, ln, m, shutdownTimeout) }()
	return "http://" + ln.Addr().String(), cancel, errCh
}

func httpPost(t *testing.T, base string) (*http.Response, error) {
	t.Helper()
	client := &http.Client{Timeout: testTimeout}
	return client.Post(base+"/tasks", "application/json", strings.NewReader(`{"url":"https://example.com"}`))
}

func waitServe(t *testing.T, errCh <-chan error) error {
	t.Helper()
	select {
	case err := <-errCh:
		return err
	case <-time.After(testTimeout):
		t.Fatal("serve did not return")
		return nil
	}
}

func TestServeCleanShutdown(t *testing.T) {
	m := newTestManager(t, URLAnalyzer{}, 2, 5)
	_, cancel, errCh := startServer(t, m, testTimeout)

	cancel()

	if err := waitServe(t, errCh); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestGracefulShutdownFinishesAcceptedTasks(t *testing.T) {
	m, b := newBlockingManager(t, 2, 4)
	base, cancel, errCh := startServer(t, m, testTimeout)

	for i := 0; i < 3; i++ {
		resp, err := httpPost(t, base)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST %d: status = %d, want 202", i+1, resp.StatusCode)
		}
		if i < 2 {
			waitStarted(t, b, 1)
		}
	}

	cancel()
	b.open()

	if err := waitServe(t, errCh); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, id := range []string{"task-1", "task-2", "task-3"} {
		task, err := m.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if task.Status != StatusCompleted {
			t.Errorf("task %s status = %s, want completed", id, task.Status)
		}
	}
	if resp, err := httpPost(t, base); err == nil {
		resp.Body.Close()
		t.Fatal("server still accepts requests after shutdown")
	}
	stopWithTimeout(t, m)
}

func TestShutdownTimeoutIsReported(t *testing.T) {
	m, b := newBlockingManager(t, 2, 4)
	base, cancel, errCh := startServer(t, m, 20*time.Millisecond)

	for i := 0; i < 2; i++ {
		resp, err := httpPost(t, base)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	waitStarted(t, b, 2)

	cancel()

	err := waitServe(t, errCh)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}

	stopWithTimeout(t, m)
	for _, id := range []string{"task-1", "task-2"} {
		task, _ := m.Get(id)
		if task.Status != StatusFailed || !strings.Contains(task.Error, "context canceled") {
			t.Errorf("task %s: status=%s error=%q, want failed by cancellation", id, task.Status, task.Error)
		}
		if task.Result != (Result{}) {
			t.Errorf("task %s must have an empty result: %+v", id, task.Result)
		}
	}
}

func TestServeFailureStopsWorkers(t *testing.T) {
	m := newTestManager(t, URLAnalyzer{}, 2, 5)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()

	errCh := make(chan error, 1)
	go func() { errCh <- serve(context.Background(), ln, m, testTimeout) }()

	if err := waitServe(t, errCh); err == nil {
		t.Fatal("expected an error from a closed listener")
	}
	if _, err := m.Enqueue("https://example.com"); !errors.Is(err, ErrStopped) {
		t.Fatalf("err = %v, want ErrStopped: the pool must be stopped when the server fails", err)
	}
}
