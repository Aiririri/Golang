package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

type failingAnalyzer struct{}

func (failingAnalyzer) Validate(string) error { return nil }
func (failingAnalyzer) Analyze(context.Context, string) (Result, error) {
	return Result{}, errors.New("boom")
}

func newTestManager(t *testing.T, a Analyzer, workers, queueSize int) *Manager {
	t.Helper()
	m, err := NewManager(a, workers, queueSize)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(m.Stop)
	return m
}

func newManager(t *testing.T) *Manager {
	t.Helper()
	return newTestManager(t, URLAnalyzer{}, 2, 10)
}

func waitStatus(t *testing.T, m *Manager, id string, want Status) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		task, err := m.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if task.Status == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("task %s did not reach status %s", id, want)
}

func TestNewManagerInvalidConfig(t *testing.T) {
	tests := []struct {
		name      string
		workers   int
		queueSize int
	}{
		{"one worker", 1, 5},
		{"zero workers", 0, 5},
		{"negative workers", -1, 5},
		{"zero queue", 2, 0},
		{"negative queue", 2, -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, err := NewManager(URLAnalyzer{}, tc.workers, tc.queueSize)
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("err = %v, want ErrInvalidConfig", err)
			}
			if m != nil {
				t.Fatal("manager must be nil on invalid configuration")
			}
		})
	}
}

func TestCreateSuccess(t *testing.T) {
	m := newManager(t)
	task, err := m.Create("https://example.com/a")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if task.ID == "" {
		t.Error("ID is empty")
	}
	if task.Status != StatusPending {
		t.Errorf("status = %s, want pending", task.Status)
	}
}

func TestCreateInvalidInput(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"empty", ""},
		{"whitespace", "   "},
		{"no scheme", "example.com"},
		{"bad scheme", "ftp://example.com"},
		{"bad port", "http://example.com:99999"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newManager(t)
			_, err := m.Create(tc.input)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
			if len(m.tasks) != 0 {
				t.Fatalf("invalid task was stored, tasks = %d", len(m.tasks))
			}
		})
	}
}

func TestGet(t *testing.T) {
	m := newManager(t)
	created, _ := m.Create("https://example.com")

	got, err := m.Get(created.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.ID != created.ID || got.Input != "https://example.com" {
		t.Fatalf("got %+v, want task %s", got, created.ID)
	}
}

func TestGetNotFound(t *testing.T) {
	_, err := newManager(t).Get("task-999")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestGetReturnsCopy(t *testing.T) {
	m := newManager(t)
	created, _ := m.Create("https://example.com")

	got, _ := m.Get(created.ID)
	got.Status = StatusCompleted
	got.Input = "changed"

	again, _ := m.Get(created.ID)
	if again.Status != StatusPending || again.Input != "https://example.com" {
		t.Fatalf("stored task was modified through a returned copy: %+v", again)
	}
}

func TestSubmitAndProcess(t *testing.T) {
	m := newManager(t)
	created, _ := m.Create("https://Example.com:8443/docs/go?lang=en&v=1")

	if err := m.Submit(created.ID); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	m.Stop()

	task, _ := m.Get(created.ID)
	if task.Status != StatusCompleted {
		t.Fatalf("status = %s, want completed", task.Status)
	}
	want := Result{
		Scheme: "https", Host: "example.com", Port: 8443, IsSecure: true,
		Path: "/docs/go", PathDepth: 2, QueryParams: 2,
	}
	if task.Result != want {
		t.Fatalf("result = %+v, want %+v", task.Result, want)
	}
}

func TestSubmitNotFound(t *testing.T) {
	err := newManager(t).Submit("task-999")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestSubmitCompletedTaskAgain(t *testing.T) {
	m := newManager(t)
	created, _ := m.Create("https://example.com")
	if err := m.Submit(created.ID); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, created.ID, StatusCompleted)

	err := m.Submit(created.ID)
	if !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("err = %v, want ErrInvalidTransition", err)
	}
	task, _ := m.Get(created.ID)
	if task.Status != StatusCompleted {
		t.Fatalf("status = %s, completed task must stay completed", task.Status)
	}
}

func TestProcessFailure(t *testing.T) {
	m := newTestManager(t, failingAnalyzer{}, 2, 5)
	created, _ := m.Create("anything")
	if err := m.Submit(created.ID); err != nil {
		t.Fatal(err)
	}
	m.Stop()

	task, _ := m.Get(created.ID)
	if task.Status != StatusFailed || task.Error != "boom" {
		t.Fatalf("got status=%s error=%q, want failed / boom", task.Status, task.Error)
	}
	if task.Result != (Result{}) {
		t.Fatalf("failed task must have an empty result: %+v", task.Result)
	}
}

func TestMultipleIndependentTasks(t *testing.T) {
	m := newManager(t)
	a, _ := m.Create("https://a.example.com/one")
	b, _ := m.Create("http://b.example.org:8080/x/y/z")
	c, _ := m.Create("https://c.example.net")

	if a.ID == b.ID || b.ID == c.ID || a.ID == c.ID {
		t.Fatalf("IDs are not unique: %s %s %s", a.ID, b.ID, c.ID)
	}

	if err := m.Submit(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Submit(b.ID); err != nil {
		t.Fatal(err)
	}
	m.Stop()

	ga, _ := m.Get(a.ID)
	gb, _ := m.Get(b.ID)
	gc, _ := m.Get(c.ID)

	if ga.Status != StatusCompleted || ga.Result.Host != "a.example.com" || ga.Result.PathDepth != 1 {
		t.Errorf("task a is wrong: %+v", ga)
	}
	if gb.Status != StatusCompleted || gb.Result.Host != "b.example.org" || gb.Result.Port != 8080 || gb.Result.PathDepth != 3 {
		t.Errorf("task b is wrong: %+v", gb)
	}
	if gc.Status != StatusPending || gc.Result != (Result{}) {
		t.Errorf("task c must be pending with an empty result: %+v", gc)
	}
}
