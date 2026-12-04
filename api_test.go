package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func request(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func postTask(h http.Handler, url string) *httptest.ResponseRecorder {
	return request(h, http.MethodPost, "/tasks", fmt.Sprintf(`{"url":%q}`, url))
}

func decodeTask(t *testing.T, rec *httptest.ResponseRecorder) taskResponse {
	t.Helper()
	var resp taskResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response is not valid JSON: %v\nbody: %s", err, rec.Body.String())
	}
	return resp
}

func decodeError(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var resp errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("error response is not valid JSON: %v\nbody: %s", err, rec.Body.String())
	}
	return resp.Error
}

func newAPI(t *testing.T) (*Manager, http.Handler) {
	t.Helper()
	m := newTestManager(t, URLAnalyzer{}, 2, 10)
	return m, NewHandler(m)
}

func TestCreateTaskHTTP(t *testing.T) {
	_, h := newAPI(t)

	rec := postTask(h, "https://example.com/a")

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	resp := decodeTask(t, rec)
	if resp.ID == "" {
		t.Fatal("id is empty")
	}
	if resp.Status != StatusQueued {
		t.Fatalf("status = %s, want queued", resp.Status)
	}
	if resp.Result != nil {
		t.Fatalf("result must not be present yet: %+v", resp.Result)
	}
	if loc := rec.Header().Get("Location"); loc != "/tasks/"+resp.ID {
		t.Fatalf("Location = %q, want /tasks/%s", loc, resp.ID)
	}
}

func TestCreateTaskInvalidRequests(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{"truncated json", `{"url":`, http.StatusBadRequest},
		{"empty body", ``, http.StatusBadRequest},
		{"not json", `hello`, http.StatusBadRequest},
		{"json array", `[]`, http.StatusBadRequest},
		{"unknown field", `{"link":"https://example.com"}`, http.StatusBadRequest},
		{"wrong type", `{"url":123}`, http.StatusBadRequest},
		{"data after json", `{"url":"https://example.com"} {}`, http.StatusBadRequest},
		{"empty url", `{"url":""}`, http.StatusBadRequest},
		{"blank url", `{"url":"   "}`, http.StatusBadRequest},
		{"missing url", `{}`, http.StatusBadRequest},
		{"no scheme", `{"url":"example.com"}`, http.StatusBadRequest},
		{"unsupported scheme", `{"url":"ftp://example.com"}`, http.StatusBadRequest},
		{"bad port", `{"url":"http://example.com:99999"}`, http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, h := newAPI(t)

			rec := request(h, http.MethodPost, "/tasks", tc.body)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if decodeError(t, rec) == "" {
				t.Fatal("error message is empty")
			}
			if _, err := m.Get("task-1"); err == nil {
				t.Fatal("invalid request must not create a task")
			}
		})
	}
}

func TestCreateTaskBodyTooLarge(t *testing.T) {
	_, h := newAPI(t)
	body := `{"url":"https://example.com/` + strings.Repeat("a", 2<<20) + `"}`

	rec := request(h, http.MethodPost, "/tasks", body)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rec.Code)
	}
}

func TestGetTaskHTTP(t *testing.T) {
	m, h := newAPI(t)
	created := decodeTask(t, postTask(h, "https://Example.com:8443/docs/go?lang=en&v=1#top"))
	m.Stop()

	rec := request(h, http.MethodGet, "/tasks/"+created.ID, "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	resp := decodeTask(t, rec)
	if resp.ID != created.ID || resp.Status != StatusCompleted {
		t.Fatalf("got id=%s status=%s, want %s completed", resp.ID, resp.Status, created.ID)
	}
	want := Result{
		Scheme: "https", Host: "example.com", Port: 8443, IsSecure: true,
		Path: "/docs/go", PathDepth: 2, QueryParams: 2, HasFragment: true,
	}
	if resp.Result == nil || *resp.Result != want {
		t.Fatalf("result = %+v, want %+v", resp.Result, want)
	}
}

func TestGetTaskJSONFieldNames(t *testing.T) {
	m, h := newAPI(t)
	created := decodeTask(t, postTask(h, "https://example.com/a"))
	m.Stop()

	rec := request(h, http.MethodGet, "/tasks/"+created.ID, "")

	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	result, ok := raw["result"].(map[string]any)
	if !ok {
		t.Fatalf("result object is missing: %s", rec.Body.String())
	}
	for _, key := range []string{"scheme", "host", "port", "is_secure", "path", "path_depth", "query_params", "has_fragment"} {
		if _, ok := result[key]; !ok {
			t.Errorf("result has no field %q", key)
		}
	}
}

func TestGetTaskNotFound(t *testing.T) {
	_, h := newAPI(t)

	rec := request(h, http.MethodGet, "/tasks/task-999", "")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if decodeError(t, rec) == "" {
		t.Fatal("error message is empty")
	}
}

func TestMethodNotAllowed(t *testing.T) {
	_, h := newAPI(t)
	tests := []struct{ method, path string }{
		{http.MethodGet, "/tasks"},
		{http.MethodPut, "/tasks"},
		{http.MethodDelete, "/tasks/task-1"},
		{http.MethodPost, "/tasks/task-1"},
	}
	for _, tc := range tests {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			rec := request(h, tc.method, tc.path, "")
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("status = %d, want 405", rec.Code)
			}
		})
	}
}

func TestHTTPProcessingIsAsynchronous(t *testing.T) {
	m, b := newBlockingManager(t, 2, 4)
	h := NewHandler(m)

	recCh := make(chan *httptest.ResponseRecorder, 1)
	go func() { recCh <- postTask(h, "https://example.com") }()

	var rec *httptest.ResponseRecorder
	select {
	case rec = <-recCh:
	case <-time.After(testTimeout):
		t.Fatal("POST /tasks did not return while the task was still processing")
	}
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	id := decodeTask(t, rec).ID

	waitStarted(t, b, 1)
	got := decodeTask(t, request(h, http.MethodGet, "/tasks/"+id, ""))
	if got.Status != StatusProcessing || got.Result != nil {
		t.Fatalf("got status=%s result=%v, want processing without result", got.Status, got.Result)
	}

	b.open()
	m.Stop()

	got = decodeTask(t, request(h, http.MethodGet, "/tasks/"+id, ""))
	if got.Status != StatusCompleted || got.Result == nil || got.Result.Host != "https://example.com" {
		t.Fatalf("got %+v, want completed with the analyzer result", got)
	}
}

func TestRequestContextDoesNotCancelAcceptedTask(t *testing.T) {
	m, b := newBlockingManager(t, 2, 4)
	h := NewHandler(m)

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/tasks", strings.NewReader(`{"url":"https://example.com"}`)).WithContext(ctx)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	id := decodeTask(t, rec).ID

	waitStarted(t, b, 1)
	cancel()

	b.open()
	m.Stop()

	got, _ := m.Get(id)
	if got.Status != StatusCompleted {
		t.Fatalf("status = %s (error %q), want completed: canceling the request must not cancel the task", got.Status, got.Error)
	}
}

func TestConcurrentHTTPRequests(t *testing.T) {
	const tasks = 40
	m := newTestManager(t, URLAnalyzer{}, 4, tasks)
	srv := httptest.NewServer(NewHandler(m))
	t.Cleanup(srv.Close)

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
				resp, err := http.Get(srv.URL + "/tasks/task-1")
				if err == nil {
					resp.Body.Close()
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
			body := fmt.Sprintf(`{"url":"https://host%d.example.com/p%d"}`, i, i)
			resp, err := http.Post(srv.URL+"/tasks", "application/json", strings.NewReader(body))
			if err != nil {
				t.Errorf("POST: %v", err)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusAccepted {
				t.Errorf("POST status = %d, want 202", resp.StatusCode)
				return
			}
			var tr taskResponse
			if err := json.NewDecoder(resp.Body).Decode(&tr); err != nil {
				t.Errorf("decode: %v", err)
				return
			}
			ids[i] = tr.ID
		}(i)
	}
	writers.Wait()
	m.Stop()
	close(done)
	readers.Wait()

	seen := make(map[string]bool)
	for i, id := range ids {
		if id == "" || seen[id] {
			t.Fatalf("task %d: missing or duplicate id %q", i, id)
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

func TestQueueFullHTTP(t *testing.T) {
	m, b := newBlockingManager(t, 2, 1)
	h := NewHandler(m)

	for i := 0; i < 2; i++ {
		if rec := postTask(h, "https://example.com"); rec.Code != http.StatusAccepted {
			t.Fatalf("POST %d: status = %d, want 202", i+1, rec.Code)
		}
		waitStarted(t, b, 1)
	}
	if rec := postTask(h, "https://example.com"); rec.Code != http.StatusAccepted {
		t.Fatalf("queue has room: status = %d, want 202", rec.Code)
	}

	rec := postTask(h, "https://example.com")

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("Retry-After header is missing")
	}
	if msg := decodeError(t, rec); !strings.Contains(msg, "queue is full") {
		t.Fatalf("error = %q, want a queue is full message", msg)
	}
	if rec := request(h, http.MethodGet, "/tasks/task-4", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("rejected request must not create a task, GET status = %d", rec.Code)
	}

	b.open()
	m.Stop()

	for _, id := range []string{"task-1", "task-2", "task-3"} {
		task, _ := m.Get(id)
		if task.Status != StatusCompleted {
			t.Errorf("task %s status = %s, want completed", id, task.Status)
		}
	}
}

func TestSubmissionRejectedAfterShutdown(t *testing.T) {
	m, h := newAPI(t)
	m.Stop()

	rec := postTask(h, "https://example.com")

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if msg := decodeError(t, rec); !strings.Contains(msg, "stopped") {
		t.Fatalf("error = %q, want a stopped message", msg)
	}
}

func TestReadingStillWorksAfterShutdown(t *testing.T) {
	m, h := newAPI(t)
	created := decodeTask(t, postTask(h, "https://example.com"))
	m.Stop()

	rec := request(h, http.MethodGet, "/tasks/"+created.ID, "")

	if rec.Code != http.StatusOK || decodeTask(t, rec).Status != StatusCompleted {
		t.Fatalf("GET after shutdown: status = %d, body: %s", rec.Code, rec.Body.String())
	}
}
