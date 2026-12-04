package main

import (
	"errors"
	"fmt"
)

var (
	ErrInvalidInput      = errors.New("invalid input")
	ErrNotFound          = errors.New("task not found")
	ErrInvalidTransition = errors.New("invalid state transition")
	ErrQueueFull         = errors.New("queue is full")
	ErrStopped           = errors.New("worker pool is stopped")
	ErrInvalidConfig     = errors.New("invalid configuration")
)

type Status string

const (
	StatusPending    Status = "pending"
	StatusQueued     Status = "queued"
	StatusProcessing Status = "processing"
	StatusCompleted  Status = "completed"
	StatusFailed     Status = "failed"
)

type Result struct {
	Scheme      string `json:"scheme"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	IsSecure    bool   `json:"is_secure"`
	Path        string `json:"path"`
	PathDepth   int    `json:"path_depth"`
	QueryParams int    `json:"query_params"`
	HasFragment bool   `json:"has_fragment"`
}

type Task struct {
	ID     string
	Input  string
	Status Status
	Result Result
	Error  string
}

func NewTask(id, input string) *Task {
	return &Task{ID: id, Input: input, Status: StatusPending}
}

func canMove(from, to Status) bool {
	switch from {
	case StatusPending:
		return to == StatusQueued
	case StatusQueued:
		return to == StatusProcessing
	case StatusProcessing:
		return to == StatusCompleted || to == StatusFailed
	}
	return false
}

func (t *Task) moveTo(next Status) error {
	if !canMove(t.Status, next) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, t.Status, next)
	}
	t.Status = next
	return nil
}
