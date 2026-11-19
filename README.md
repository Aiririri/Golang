# SIS: URL Analyzer (Checkpoint 1)

A small synchronous, in-memory Go application. A **task** is a unit of work:
analyze one URL and produce a result.

## Run

```bash
go run .                              # demo with sample URLs
go run . https://go.dev/doc/install   # your own URLs

gofmt -l .
go vet ./...
go test ./...
```

## Input, processing, result

- **Input:** a URL string.
- **Validation:** not empty; parsable; scheme is `http` or `https`; host is present;
  port (if given) is 1-65535. Invalid input is rejected with an error wrapping `ErrInvalidInput`.
- **Processing:** parse the URL and extract scheme, host, port (explicit or default),
  secure flag, path, path depth, number of query parameters and fragment flag.
- **Result:** a `Result` struct stored in the task.

## Task lifecycle

```
pending --> processing --> completed
                |
                +--------> failed
```

| From         | Allowed to            |
|--------------|-----------------------|
| `pending`    | `processing`          |
| `processing` | `completed`, `failed` |
| `completed`  | nothing (final)       |
| `failed`     | nothing (final)       |

Any other transition (for example, processing a completed task again) returns
`ErrInvalidTransition` and leaves the task unchanged.

## Errors

Checked with `errors.Is`: `ErrInvalidInput`, `ErrNotFound`, `ErrInvalidTransition`.
Application errors are returned, never raised with `panic`.

## Files

| File          | Purpose                                                       |
|---------------|---------------------------------------------------------------|
| `task.go`     | `Task`, `Status`, `Result`, errors, allowed transitions       |
| `analyzer.go` | `URLAnalyzer`: validation and analysis                        |
| `manager.go`  | `Analyzer` interface, `Manager` (map storage, Create/Get/Process) |
| `main.go`     | demo                                                          |

## Design notes

- `Analyzer` is an interface, so the manager does not depend on URLs. Tests use a fake analyzer
  to cover the `failed` path.
- Tasks are stored as `map[string]*Task`: a task is a mutable entity with an identity,
  so a pointer is used, and `Process` changes it in place.
- `Manager` is not safe for concurrent use yet. Concurrency is Checkpoint 2.
