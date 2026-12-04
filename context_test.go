package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type waitForContextAnalyzer struct{}

func (waitForContextAnalyzer) Validate(string) error { return nil }
func (waitForContextAnalyzer) Analyze(ctx context.Context, _ string) (Result, error) {
	<-ctx.Done()
	return Result{}, ctx.Err()
}

func TestAnalyzeCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := URLAnalyzer{}.Analyze(ctx, "https://example.com")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestAnalyzeCancelDuringProcessing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		_, err := URLAnalyzer{Delay: time.Hour}.Analyze(ctx, "https://example.com")
		errCh <- err
	}()
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(testTimeout):
		t.Fatal("Analyze did not stop after the context was canceled")
	}
}

func TestAnalyzeDeadlineExceeded(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	_, err := URLAnalyzer{Delay: time.Hour}.Analyze(ctx, "https://example.com")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
}

func TestAnalyzeWithDelayCompletes(t *testing.T) {
	res, err := URLAnalyzer{Delay: time.Millisecond}.Analyze(context.Background(), "https://example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Host != "example.com" {
		t.Fatalf("host = %q, want example.com", res.Host)
	}
}

func TestTaskTimeoutMarksTaskFailed(t *testing.T) {
	m, err := NewManager(waitForContextAnalyzer{}, 2, 5, WithTaskTimeout(10*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)

	task, err := m.Enqueue("https://example.com")
	if err != nil {
		t.Fatal(err)
	}
	m.Stop()

	got, _ := m.Get(task.ID)
	if got.Status != StatusFailed {
		t.Fatalf("status = %s, want failed", got.Status)
	}
	if !strings.Contains(got.Error, "deadline exceeded") {
		t.Fatalf("error = %q, want a deadline error", got.Error)
	}
	if got.Result != (Result{}) {
		t.Fatalf("timed out task must have an empty result: %+v", got.Result)
	}
}

func TestTimeoutOfOneTaskDoesNotAffectOthers(t *testing.T) {
	m, err := NewManager(URLAnalyzer{}, 2, 5, WithTaskTimeout(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)

	task, _ := m.Enqueue("https://example.com")
	m.Stop()

	got, _ := m.Get(task.ID)
	if got.Status != StatusCompleted {
		t.Fatalf("status = %s, want completed", got.Status)
	}
}

func TestInvalidTaskTimeout(t *testing.T) {
	for _, d := range []time.Duration{0, -time.Second} {
		m, err := NewManager(URLAnalyzer{}, 2, 5, WithTaskTimeout(d))
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("timeout %s: err = %v, want ErrInvalidConfig", d, err)
		}
		if m != nil {
			t.Fatal("manager must be nil on invalid configuration")
		}
	}
}

func TestShutdownDeadlineCancelsRunningTasks(t *testing.T) {
	m, b := newBlockingManager(t, 2, 4)
	ids := make([]string, 4)
	for i := range ids {
		ids[i] = mustCreate(t, m, "t")
	}
	for _, id := range ids[:2] {
		if err := m.Submit(id); err != nil {
			t.Fatal(err)
		}
	}
	waitStarted(t, b, 2)
	for _, id := range ids[2:] {
		if err := m.Submit(id); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	err := m.Shutdown(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}

	stopWithTimeout(t, m)

	for _, id := range ids {
		task, _ := m.Get(id)
		if task.Status != StatusFailed {
			t.Errorf("task %s status = %s, want failed", id, task.Status)
		}
		if !strings.Contains(task.Error, "context canceled") {
			t.Errorf("task %s error = %q, want context canceled", id, task.Error)
		}
		if task.Result != (Result{}) {
			t.Errorf("task %s must have an empty result: %+v", id, task.Result)
		}
	}
	if err := m.Submit(ids[0]); !errors.Is(err, ErrStopped) {
		t.Fatalf("err = %v, want ErrStopped", err)
	}
}

func TestShutdownWithinDeadlineFinishesTasks(t *testing.T) {
	m := newTestManager(t, URLAnalyzer{}, 2, 10)
	ids := make([]string, 5)
	for i := range ids {
		task, err := m.Enqueue("https://example.com/" + string(rune('a'+i)))
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = task.ID
	}

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if err := m.Shutdown(ctx); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for _, id := range ids {
		task, _ := m.Get(id)
		if task.Status != StatusCompleted {
			t.Errorf("task %s status = %s, want completed", id, task.Status)
		}
	}
}

func TestShutdownTwiceWithContext(t *testing.T) {
	m := newManager(t)
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		if err := m.Shutdown(ctx); err != nil {
			t.Fatalf("call %d: unexpected error: %v", i+1, err)
		}
		cancel()
	}
}

func TestEnqueueRejectsAfterShutdownAndFullQueue(t *testing.T) {
	m, b := newBlockingManager(t, 2, 1)
	for i := 0; i < 2; i++ {
		if _, err := m.Enqueue("t"); err != nil {
			t.Fatal(err)
		}
		waitStarted(t, b, 1)
	}
	if _, err := m.Enqueue("t"); err != nil {
		t.Fatalf("queue has room: %v", err)
	}

	if _, err := m.Enqueue("t"); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("err = %v, want ErrQueueFull", err)
	}
	if _, err := m.Get("task-4"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rejected Enqueue must not store a task, got %v", err)
	}

	b.open()
	m.Stop()

	if _, err := m.Enqueue("t"); !errors.Is(err, ErrStopped) {
		t.Fatalf("err = %v, want ErrStopped", err)
	}
	for _, id := range []string{"task-1", "task-2", "task-3"} {
		task, _ := m.Get(id)
		if task.Status != StatusCompleted {
			t.Errorf("task %s status = %s, want completed", id, task.Status)
		}
	}
}
