# SIS: URL Analyzer (Checkpoint 3)

An in-memory Go service. A task is a unit of work: analyze one URL and produce a result.
Tasks are accepted over HTTP, queued in a bounded queue and processed by a pool of workers.

## Build and run

```bash
go build -o sis .
./sis                                   # listens on :8080
./sis -addr :9000 -workers 4 -queue 20  # custom settings
go run . -delay 2s                      # simulate slow processing (useful to watch shutdown)
```

Flags:

| Flag | Default | Meaning |
|------|---------|---------|
| `-addr` | `:8080` | listen address |
| `-workers` | `3` | number of worker goroutines (at least 2) |
| `-queue` | `10` | capacity of the task queue |
| `-task-timeout` | `30s` | time limit for processing one task |
| `-shutdown-timeout` | `10s` | time limit for graceful shutdown |
| `-delay` | `0` | extra simulated processing time per task (stands in for a slow operation such as a network lookup) |

Stop the server with Ctrl+C or SIGTERM.

## HTTP API

### POST /tasks

Creates a task and puts it into the queue. It returns immediately, without waiting for processing.

```bash
curl -i -X POST localhost:8080/tasks -d '{"url":"https://example.com:8443/docs/go?lang=en#top"}'
```

```
HTTP/1.1 202 Accepted
Content-Type: application/json
Location: /tasks/task-1

{"id":"task-1","status":"queued","url":"https://example.com:8443/docs/go?lang=en#top"}
```

Windows cmd does not understand single quotes. Use `curl.exe -X POST localhost:8080/tasks -d "{\"url\":\"https://go.dev\"}"`.

### GET /tasks/{id}

Returns the current state of the task and the result when it is ready.

```bash
curl localhost:8080/tasks/task-1
```

```json
{
  "id": "task-1",
  "status": "completed",
  "url": "https://example.com:8443/docs/go?lang=en#top",
  "result": {
    "scheme": "https", "host": "example.com", "port": 8443, "is_secure": true,
    "path": "/docs/go", "path_depth": 2, "query_params": 1, "has_fragment": true
  }
}
```

If processing failed or timed out, the response has `"status": "failed"` and an `"error"` field, and no `result`.

### Status codes

| Code | When |
|------|------|
| 202 | task accepted and queued |
| 200 | task found |
| 400 | malformed JSON, unknown field, empty body, or invalid URL (empty, no host, not http/https, bad port) |
| 404 | task does not exist |
| 405 | wrong method for the path |
| 413 | request body larger than 1 MB |
| 503 | queue is full (with `Retry-After: 1`) or the service is shutting down |

Errors are JSON: `{"error": "message"}`.

## How the API uses the worker pool

- `POST /tasks` calls `Manager.Enqueue`. It validates the URL, and under one lock checks that the pool is running
  and tries to put the task ID into the bounded channel without blocking. If the queue is full, no task is created
  and the client gets 503, so rejected requests do not pile up in memory.
- Handlers never analyze URLs themselves. Only worker goroutines call the analyzer.
- `GET /tasks/{id}` takes a read lock and returns a copy of the task, so it works while other tasks are being processed.
- Each request is handled in its own goroutine by `net/http`, and all shared data is protected by the manager's `sync.RWMutex`.

```
POST /tasks --> Enqueue --> bounded queue --> worker 1 --\
                                          --> worker 2 ---+--> analyzer --> result stored in the task
GET /tasks/{id} --> Get (read lock) <-----> worker 3 --/
```

## Task lifecycle

```
pending --> queued --> processing --> completed
                           |
                           +--------> failed
```

| From | Allowed to |
|------|------------|
| pending | queued |
| queued | processing |
| processing | completed, failed |
| completed, failed | nothing (final) |

`pending` is used only when a task is created with `Create` and not yet submitted. Tasks created through HTTP start as `queued`.

## Cancellation and timeouts

- Every task is processed with its own context: `context.WithTimeout(manager context, task timeout)`.
  The analyzer receives this context (`Analyze(ctx, input)`) and stops when it is done.
- The context is derived from the manager's own context, not from the HTTP request. A client that disconnects
  or cancels its request does not cancel a task that was already accepted.
- If the task timeout expires, the task ends as `failed` with the error `context deadline exceeded`.
  It is never marked `completed` and has no result.
- The manager context is canceled only when shutdown runs out of time (see below). Running and queued tasks then end as
  `failed` with `context canceled`, so no task stays in `queued` or `processing`.
- The URL analyzer is fast, so `-delay` adds a cancellable wait to make timeouts and cancellation visible.

## Graceful shutdown

1. On Ctrl+C or SIGTERM a shutdown deadline (`-shutdown-timeout`) starts.
2. `http.Server.Shutdown` stops the listener and waits for requests that are already running. New connections are refused.
3. `Manager.Shutdown` marks the pool as stopped (new submissions get `ErrStopped`, HTTP 503) and closes the queue.
4. Workers finish every task that was already accepted, then exit. Shutdown waits for them with a `WaitGroup`.
5. If everything finishes before the deadline, the program exits normally.
6. If the deadline expires first, the manager context is canceled so running tasks stop, the error
   `shutdown: context deadline exceeded` is reported and the program exits with code 1. In this case
   not all accepted tasks are guaranteed to finish normally: unfinished ones end as `failed`.

The queue is closed by the manager under the same lock that `Submit` and `Enqueue` use, so sending to a closed channel is impossible.
Calling shutdown more than once is safe.

## Errors

`ErrInvalidInput`, `ErrNotFound`, `ErrInvalidTransition`, `ErrQueueFull`, `ErrStopped`, `ErrInvalidConfig`.
They are returned as errors, checked with `errors.Is` and mapped to HTTP status codes in `api.go`.

## Files

- `task.go`: Task, Status, Result, errors, allowed transitions
- `analyzer.go`: URL validation and context-aware analysis
- `manager.go`: Analyzer interface, Manager, bounded queue, worker pool, Enqueue, Shutdown
- `api.go`: HTTP handlers
- `server.go`: HTTP server with graceful shutdown
- `main.go`: flags and signal handling
- `*_test.go`: unit and integration tests

## Tests

```bash
gofmt -l .
go vet ./...
go test ./...
go test -race ./...
```

Tests cover the HTTP API (`httptest`), asynchronous processing, a full queue, concurrent requests, context cancellation,
task and shutdown timeouts, graceful shutdown with a real listener, and rejection of submissions after shutdown.
Tests that need tasks to be "in progress" use a blocking analyzer controlled with channels instead of `time.Sleep`.
