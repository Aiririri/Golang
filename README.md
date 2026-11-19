# SIS: URL Analyzer (Checkpoint 2)

A small in-memory Go application. A task is a unit of work: analyze one URL and produce a result.
Checkpoint 2 adds concurrent processing with a worker pool and a bounded queue.

## Run

```bash
go run .
go run . https://go.dev/doc/install https://example.com:8080/a/b?x=1

gofmt -l .
go vet ./...
go test ./...
go test -race ./...
```

## Task processing logic

- Input: a URL string.
- Validation: not empty, parsable, scheme is http or https, host is present, port (if given) is 1-65535.
  Invalid input is rejected with ErrInvalidInput.
- Processing: the URL is parsed into scheme, host, port, secure flag, path, path depth,
  number of query parameters and fragment flag.
- Result: a Result struct stored in the task.

## Creating and submitting tasks

```go
m, err := NewManager(URLAnalyzer{}, 3, 10)
t, err := m.Create("https://example.com")
err = m.Submit(t.ID)
got, err := m.Get(t.ID)
m.Stop()
```

- Create validates the input, assigns an ID and stores the task as pending. Nothing is processed yet.
- Submit puts the task ID into the queue and returns immediately. It does not wait for processing.
- Get returns a copy of the task at any time, also while other tasks are being processed.
- Stop shuts the pool down and waits for the workers.

## Worker pool

- NewManager starts a fixed number of worker goroutines (at least 2). The demo in main.go uses 3 workers.
- All workers read task IDs from one shared channel (the queue). A worker takes a task, processes it,
  and then takes the next one. Workers do not exit after a single task.
- Different workers process different tasks at the same time. The order in which tasks finish is not guaranteed.
- The number of goroutines never depends on the number of tasks.

```
Create --> tasks map (protected by a mutex)
Submit --> queue (bounded channel) --> worker 1 --\
                                   --> worker 2 ---+--> analyzer --> result stored in the task
                                   --> worker 3 --/
```

## Queue capacity and full queue

- The queue is a buffered channel. The capacity is set in NewManager (10 in the demo).
- When the queue is full, Submit does not block. It returns ErrQueueFull right away and the task
  stays pending, so it can be submitted again later.

## Task lifecycle

```
pending --> queued --> processing --> completed
                           |
                           +--------> failed
```

| From       | Allowed to          |
|------------|---------------------|
| pending    | queued              |
| queued     | processing          |
| processing | completed, failed   |
| completed  | nothing (final)     |
| failed     | nothing (final)     |

- pending: created, not submitted.
- queued: accepted by Submit and waiting in the queue.
- processing: a worker is analyzing the task.
- completed: the result is stored. failed: the analyzer returned an error, which is stored in the task.

Submitting a task that is not pending (queued, processing, completed or failed) returns
ErrInvalidTransition and does not change the task. A task can be processed only once.

## Synchronization

- One sync.RWMutex protects the tasks map, the ID counter, the stopped flag and every field of every Task.
- Submit, Create and the worker's state changes take the write lock. Get takes the read lock.
- Get returns a copy of the task, so callers never share memory with the stored task.
- The lock is not held while a task is being analyzed. A worker locks to move the task to
  processing, unlocks, runs the analyzer, then locks again to store the result and the final status.
- Two workers cannot process the same task: a task ID is queued only once (pending to queued is
  allowed only once), and a worker moves it to processing under the lock.
- Submit sends to the queue under the write lock using a non-blocking send, so it never waits while holding the lock.

## Stopping

- Stop sets the stopped flag and closes the queue under the lock, then waits for all workers with a WaitGroup.
- Only Manager closes the queue. Closing and sending both happen under the same lock, and Submit checks the stopped flag
  first, so a send on a closed channel is impossible.
- Workers read the queue with range, so after the close they first finish all tasks that are already in the queue
  and then exit. Accepted tasks are not lost.
- After Stop, Submit returns ErrStopped. Create still works but such tasks stay pending.
- Calling Stop again is safe: it does nothing and returns after the workers have finished.

## Errors

ErrInvalidInput, ErrNotFound, ErrInvalidTransition, ErrQueueFull, ErrStopped, ErrInvalidConfig.
They are returned as errors and checked with errors.Is.

## Files

- task.go: Task, Status, Result, errors, allowed transitions
- analyzer.go: URL validation and analysis
- manager.go: Analyzer interface, Manager, queue, worker pool, Stop
- main.go: demo
- *_test.go: unit tests; concurrency_test.go covers the worker pool, full queue, shutdown and races
