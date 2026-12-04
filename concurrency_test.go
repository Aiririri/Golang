package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testTimeout = 2 * time.Second

type blockingAnalyzer struct {
	started chan string
	release chan struct{}
	once    sync.Once
	active  atomic.Int32
	peak    atomic.Int32
}

func newBlockingAnalyzer() *blockingAnalyzer {
	return &blockingAnalyzer{
		started: make(chan string, 64),
		release: make(chan struct{}),
	}
}

func (b *blockingAnalyzer) open() {
	b.once.Do(func() { close(b.release) })
}

func (b *blockingAnalyzer) Validate(string) error { return nil }

func (b *blockingAnalyzer) Analyze(ctx context.Context, input string) (Result, error) {
	n := b.active.Add(1)
	for {
		p := b.peak.Load()
		if n <= p || b.peak.CompareAndSwap(p, n) {
			break
		}
	}
	defer b.active.Add(-1)
	b.started <- input
	select {
	case <-b.release:
		return Result{Host: input}, nil
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
}

func newBlockingManager(t *testing.T, workers, queueSize int) (*Manager, *blockingAnalyzer) {
	t.Helper()
	b := newBlockingAnalyzer()
	m := newTestManager(t, b, workers, queueSize)
	t.Cleanup(b.open)
	return m, b
}

func waitStarted(t *testing.T, b *blockingAnalyzer, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		select {
		case <-b.started:
		case <-time.After(testTimeout):
			t.Fatalf("only %d of %d tasks started processing", i, n)
		}
	}
}

func mustCreate(t *testing.T, m *Manager, input string) string {
	t.Helper()
	task, err := m.Create(input)
	if err != nil {
		t.Fatal(err)
	}
	return task.ID
}

func stopWithTimeout(t *testing.T, m *Manager) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		m.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(testTimeout):
		t.Fatal("Stop did not return: workers did not terminate")
	}
}

func TestWorkerPoolStartAndShutdown(t *testing.T) {
	m, err := NewManager(URLAnalyzer{}, 3, 5)
	if err != nil {
		t.Fatal(err)
	}
	stopWithTimeout(t, m)

	if _, ok := <-m.queue; ok {
		t.Fatal("queue must be closed and empty after Stop")
	}
}

func TestSubmitReturnsBeforeProcessingFinishes(t *testing.T) {
	m, b := newBlockingManager(t, 2, 4)
	id := mustCreate(t, m, "a")

	if err := m.Submit(id); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	waitStarted(t, b, 1)

	task, err := m.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != StatusProcessing {
		t.Fatalf("status = %s, want processing while the worker is busy", task.Status)
	}

	b.open()
	m.Stop()

	task, _ = m.Get(id)
	if task.Status != StatusCompleted {
		t.Fatalf("status = %s, want completed", task.Status)
	}
}

func TestSubmitTaskThatIsProcessing(t *testing.T) {
	m, b := newBlockingManager(t, 2, 4)
	id := mustCreate(t, m, "a")
	if err := m.Submit(id); err != nil {
		t.Fatal(err)
	}
	waitStarted(t, b, 1)

	err := m.Submit(id)
	if !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("err = %v, want ErrInvalidTransition", err)
	}

	b.open()
	m.Stop()

	if n := len(b.started); n != 0 {
		t.Fatalf("task was processed more than once, extra starts = %d", n)
	}
}

func TestTasksProcessedConcurrently(t *testing.T) {
	m, b := newBlockingManager(t, 2, 4)
	idA := mustCreate(t, m, "a")
	idB := mustCreate(t, m, "b")
	if err := m.Submit(idA); err != nil {
		t.Fatal(err)
	}
	if err := m.Submit(idB); err != nil {
		t.Fatal(err)
	}

	waitStarted(t, b, 2)
	if got := b.peak.Load(); got != 2 {
		t.Fatalf("peak concurrency = %d, want 2", got)
	}

	b.open()
	m.Stop()

	ta, _ := m.Get(idA)
	tb, _ := m.Get(idB)
	if ta.Status != StatusCompleted || ta.Result.Host != "a" {
		t.Errorf("task a is wrong: %+v", ta)
	}
	if tb.Status != StatusCompleted || tb.Result.Host != "b" {
		t.Errorf("task b is wrong: %+v", tb)
	}
}

func TestConcurrencyIsLimitedByWorkers(t *testing.T) {
	const workers, tasks = 3, 12
	m, b := newBlockingManager(t, workers, tasks)
	b.open()

	ids := make([]string, tasks)
	for i := range ids {
		ids[i] = mustCreate(t, m, fmt.Sprintf("t%d", i))
		if err := m.Submit(ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	m.Stop()

	if got := b.peak.Load(); got > workers {
		t.Fatalf("peak concurrency = %d, must not exceed %d workers", got, workers)
	}
	for i, id := range ids {
		task, _ := m.Get(id)
		if task.Status != StatusCompleted || task.Result.Host != fmt.Sprintf("t%d", i) {
			t.Errorf("task %s is wrong: %+v", id, task)
		}
	}
}

func TestQueueFull(t *testing.T) {
	m, b := newBlockingManager(t, 2, 2)
	ids := make([]string, 5)
	for i := range ids {
		ids[i] = mustCreate(t, m, fmt.Sprintf("t%d", i))
	}

	for _, id := range ids[:2] {
		if err := m.Submit(id); err != nil {
			t.Fatal(err)
		}
	}
	waitStarted(t, b, 2)

	for _, id := range ids[2:4] {
		if err := m.Submit(id); err != nil {
			t.Fatalf("queue has room, Submit failed: %v", err)
		}
	}

	err := m.Submit(ids[4])
	if !errors.Is(err, ErrQueueFull) {
		t.Fatalf("err = %v, want ErrQueueFull", err)
	}
	rejected, _ := m.Get(ids[4])
	if rejected.Status != StatusPending {
		t.Fatalf("rejected task status = %s, want pending", rejected.Status)
	}

	b.open()
	m.Stop()

	for i, id := range ids[:4] {
		task, _ := m.Get(id)
		if task.Status != StatusCompleted || task.Result.Host != fmt.Sprintf("t%d", i) {
			t.Errorf("task %s is wrong: %+v", id, task)
		}
	}
	rejected, _ = m.Get(ids[4])
	if rejected.Status != StatusPending {
		t.Fatalf("rejected task status = %s, want pending", rejected.Status)
	}
}

func TestConcurrentAccess(t *testing.T) {
	const tasks = 50
	m := newTestManager(t, URLAnalyzer{}, 4, tasks)

	done := make(chan struct{})
	var readers sync.WaitGroup
	for r := 0; r < 4; r++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				for i := 1; i <= tasks; i++ {
					_, _ = m.Get(fmt.Sprintf("task-%d", i))
				}
			}
		}()
	}

	ids := make([]string, tasks)
	var writers sync.WaitGroup
	for i := 0; i < tasks; i++ {
		writers.Add(1)
		go func(i int) {
			defer writers.Done()
			task, err := m.Create(fmt.Sprintf("https://host%d.example.com/p%d", i, i))
			if err != nil {
				t.Errorf("Create: %v", err)
				return
			}
			ids[i] = task.ID
			if err := m.Submit(task.ID); err != nil {
				t.Errorf("Submit: %v", err)
			}
		}(i)
	}
	writers.Wait()
	m.Stop()
	close(done)
	readers.Wait()

	seen := make(map[string]bool)
	for i, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate ID %s", id)
		}
		seen[id] = true
		task, err := m.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		wantHost := fmt.Sprintf("host%d.example.com", i)
		if task.Status != StatusCompleted || task.Result.Host != wantHost {
			t.Errorf("task %s: status=%s host=%s, want completed %s", id, task.Status, task.Result.Host, wantHost)
		}
	}
}

func TestSubmitAfterStop(t *testing.T) {
	m := newManager(t)
	id := mustCreate(t, m, "https://example.com")

	m.Stop()

	err := m.Submit(id)
	if !errors.Is(err, ErrStopped) {
		t.Fatalf("err = %v, want ErrStopped", err)
	}
	task, _ := m.Get(id)
	if task.Status != StatusPending {
		t.Fatalf("status = %s, want pending", task.Status)
	}
}

func TestStopTwice(t *testing.T) {
	m := newManager(t)
	stopWithTimeout(t, m)
	stopWithTimeout(t, m)
}

func TestStopConcurrently(t *testing.T) {
	m := newManager(t)
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.Stop()
		}()
	}
	wg.Wait()
}

func TestStopFinishesAcceptedTasks(t *testing.T) {
	m, b := newBlockingManager(t, 2, 4)
	ids := make([]string, 6)
	for i := range ids {
		ids[i] = mustCreate(t, m, fmt.Sprintf("t%d", i))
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

	stopped := make(chan struct{})
	go func() {
		m.Stop()
		close(stopped)
	}()
	b.open()

	select {
	case <-stopped:
	case <-time.After(testTimeout):
		t.Fatal("Stop did not return")
	}

	for i, id := range ids {
		task, _ := m.Get(id)
		if task.Status != StatusCompleted || task.Result.Host != fmt.Sprintf("t%d", i) {
			t.Errorf("accepted task %s was lost or wrong: %+v", id, task)
		}
	}
	if err := m.Submit(ids[0]); !errors.Is(err, ErrStopped) {
		t.Fatalf("err = %v, want ErrStopped", err)
	}
}

func TestSubmitDuringStop(t *testing.T) {
	const tasks = 40
	m := newTestManager(t, URLAnalyzer{}, 2, 5)

	ids := make([]string, tasks)
	for i := range ids {
		ids[i] = mustCreate(t, m, fmt.Sprintf("https://host%d.example.com", i))
	}

	errs := make([]error, tasks)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = m.Submit(ids[i])
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		m.Stop()
	}()
	wg.Wait()
	m.Stop()

	for i, id := range ids {
		task, _ := m.Get(id)
		switch {
		case errs[i] == nil:
			wantHost := fmt.Sprintf("host%d.example.com", i)
			if task.Status != StatusCompleted || task.Result.Host != wantHost {
				t.Errorf("accepted task %s was lost or wrong: %+v", id, task)
			}
		case errors.Is(errs[i], ErrQueueFull), errors.Is(errs[i], ErrStopped):
			if task.Status != StatusPending {
				t.Errorf("rejected task %s has status %s, want pending", id, task.Status)
			}
		default:
			t.Errorf("task %s: unexpected error %v", id, errs[i])
		}
	}
}
