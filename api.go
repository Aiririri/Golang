package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

const maxBodyBytes = 1 << 20

type createRequest struct {
	URL string `json:"url"`
}

type taskResponse struct {
	ID     string  `json:"id"`
	Status Status  `json:"status"`
	URL    string  `json:"url,omitempty"`
	Result *Result `json:"result,omitempty"`
	Error  string  `json:"error,omitempty"`
}

type errorResponse struct {
	Error string `json:"error"`
}

type api struct {
	manager *Manager
}

func NewHandler(m *Manager) http.Handler {
	a := &api{manager: m}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /tasks", a.createTask)
	mux.HandleFunc("GET /tasks/{id}", a.getTask)
	return mux
}

func (a *api) createTask(w http.ResponseWriter, r *http.Request) {
	req, err := decodeCreateRequest(w, r)
	if err != nil {
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			writeError(w, http.StatusRequestEntityTooLarge, "request body is too large")
		case errors.Is(err, io.EOF):
			writeError(w, http.StatusBadRequest, "request body is empty")
		default:
			writeError(w, http.StatusBadRequest, "malformed JSON: "+err.Error())
		}
		return
	}

	t, err := a.manager.Enqueue(req.URL)
	if err != nil {
		writeTaskError(w, err)
		return
	}

	w.Header().Set("Location", "/tasks/"+t.ID)
	writeJSON(w, http.StatusAccepted, toResponse(t))
}

func (a *api) getTask(w http.ResponseWriter, r *http.Request) {
	t, err := a.manager.Get(r.PathValue("id"))
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toResponse(t))
}

func decodeCreateRequest(w http.ResponseWriter, r *http.Request) (createRequest, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	var req createRequest
	if err := dec.Decode(&req); err != nil {
		return createRequest{}, err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return createRequest{}, errors.New("unexpected data after the JSON body")
	}
	return req, nil
}

func toResponse(t Task) taskResponse {
	resp := taskResponse{ID: t.ID, Status: t.Status, URL: t.Input, Error: t.Error}
	if t.Status == StatusCompleted {
		res := t.Result
		resp.Result = &res
	}
	return resp
}

func writeTaskError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrQueueFull):
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, ErrStopped):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, errorResponse{Error: msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
