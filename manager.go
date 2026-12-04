package main

import (
	"context"
	"fmt"
	"sync"
	"time"
)

const defaultTaskTimeout = 30 * time.Second

type Analyzer interface {
	Validate(input string) error
	Analyze(ctx context.Context, input string) (Result, error)
}

type Option func(*Manager)

func WithTaskTimeout(d time.Duration) Option {
	return func(m *Manager) { m.taskTimeout = d }
}

type Manager struct {
	mu          sync.RWMutex
	tasks       map[string]*Task
	lastID      int
	stopped     bool
	queue       chan string
	analyzer    Analyzer
	wg          sync.WaitGroup
	baseCtx     context.Context
	cancelBase  context.CancelFunc
	taskTimeout time.Duration
}

func NewManager(a Analyzer, workers, queueSize int, opts ...Option) (*Manager, error) {
	if workers < 2 {
		return nil, fmt.Errorf("%w: need at least 2 workers, got %d", ErrInvalidConfig, workers)
	}
	if queueSize < 1 {
		return nil, fmt.Errorf("%w: queue size must be positive, got %d", ErrInvalidConfig, queueSize)
	}

	m := &Manager{
		tasks:       make(map[string]*Task),
		queue:       make(chan string, queueSize),
		analyzer:    a,
		taskTimeout: defaultTaskTimeout,
	}
	for _, opt := range opts {
		opt(m)
	}
	if m.taskTimeout <= 0 {
		return nil, fmt.Errorf("%w: task timeout must be positive, got %s", ErrInvalidConfig, m.taskTimeout)
	}

	m.baseCtx, m.cancelBase = context.WithCancel(context.Background())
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

func (m *Manager) Enqueue(input string) (Task, error) {
	if err := m.analyzer.Validate(input); err != nil {
		return Task{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.stopped {
		return Task{}, ErrStopped
	}

	id := fmt.Sprintf("task-%d", m.lastID+1)
	t := NewTask(id, input)

	select {
	case m.queue <- id:
		m.lastID++
		m.tasks[id] = t
		if err := t.moveTo(StatusQueued); err != nil {
			return Task{}, err
		}
		return *t, nil
	default:
		return Task{}, fmt.Errorf("%w: capacity %d", ErrQueueFull, cap(m.queue))
	}
}

func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	if !m.stopped {
		m.stopped = true
		close(m.queue)
	}
	m.mu.Unlock()

	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		m.cancelBase()
		return nil
	default:
	}

	select {
	case <-done:
		m.cancelBase()
		return nil
	case <-ctx.Done():
		m.cancelBase()
		return fmt.Errorf("shutdown: %w", ctx.Err())
	}
}

func (m *Manager) Stop() {
	_ = m.Shutdown(context.Background())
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

	ctx, cancel := context.WithTimeout(m.baseCtx, m.taskTimeout)
	res, err := m.analyzer.Analyze(ctx, input)
	cancel()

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
