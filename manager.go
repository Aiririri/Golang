package main

import (
	"fmt"
	"sync"
)

type Analyzer interface {
	Validate(input string) error
	Analyze(input string) (Result, error)
}

type Manager struct {
	mu       sync.RWMutex
	tasks    map[string]*Task
	lastID   int
	stopped  bool
	queue    chan string
	analyzer Analyzer
	wg       sync.WaitGroup
}

func NewManager(a Analyzer, workers, queueSize int) (*Manager, error) {
	if workers < 2 {
		return nil, fmt.Errorf("%w: need at least 2 workers, got %d", ErrInvalidConfig, workers)
	}
	if queueSize < 1 {
		return nil, fmt.Errorf("%w: queue size must be positive, got %d", ErrInvalidConfig, queueSize)
	}

	m := &Manager{
		tasks:    make(map[string]*Task),
		queue:    make(chan string, queueSize),
		analyzer: a,
	}
	m.wg.Add(workers)
	for i := 0; i < workers; i++ {
		go m.worker()
	}
	return m, nil
}

func (m *Manager) Create(input string) (Task, error) {
	if err := m.analyzer.Validate(input); err != nil {
		return Task{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.lastID++
	t := NewTask(fmt.Sprintf("task-%d", m.lastID), input)
	m.tasks[t.ID] = t
	return *t, nil
}

func (m *Manager) Get(id string) (Task, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	t, ok := m.tasks[id]
	if !ok {
		return Task{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return *t, nil
}

func (m *Manager) Submit(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.stopped {
		return ErrStopped
	}
	t, ok := m.tasks[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if !canMove(t.Status, StatusQueued) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, t.Status, StatusQueued)
	}

	select {
	case m.queue <- id:
		return t.moveTo(StatusQueued)
	default:
		return fmt.Errorf("%w: capacity %d", ErrQueueFull, cap(m.queue))
	}
}

func (m *Manager) Stop() {
	m.mu.Lock()
	if !m.stopped {
		m.stopped = true
		close(m.queue)
	}
	m.mu.Unlock()

	m.wg.Wait()
}

func (m *Manager) worker() {
	defer m.wg.Done()
	for id := range m.queue {
		m.run(id)
	}
}

func (m *Manager) run(id string) {
	m.mu.Lock()
	t := m.tasks[id]
	if err := t.moveTo(StatusProcessing); err != nil {
		m.mu.Unlock()
		return
	}
	input := t.Input
	m.mu.Unlock()

	res, err := m.analyzer.Analyze(input)

	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		t.Error = err.Error()
		_ = t.moveTo(StatusFailed)
		return
	}
	t.Result = res
	_ = t.moveTo(StatusCompleted)
}
