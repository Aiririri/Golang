package main

import (
	"errors"
	"testing"
)

func TestMoveTo(t *testing.T) {
	tests := []struct {
		name    string
		from    Status
		to      Status
		wantErr bool
	}{
		{"pending to queued", StatusPending, StatusQueued, false},
		{"queued to processing", StatusQueued, StatusProcessing, false},
		{"processing to completed", StatusProcessing, StatusCompleted, false},
		{"processing to failed", StatusProcessing, StatusFailed, false},
		{"pending to processing", StatusPending, StatusProcessing, true},
		{"pending to completed", StatusPending, StatusCompleted, true},
		{"queued to completed", StatusQueued, StatusCompleted, true},
		{"queued to queued", StatusQueued, StatusQueued, true},
		{"processing to queued", StatusProcessing, StatusQueued, true},
		{"completed to queued", StatusCompleted, StatusQueued, true},
		{"failed to queued", StatusFailed, StatusQueued, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			task := NewTask("task-1", "http://a.b")
			task.Status = tc.from

			err := task.moveTo(tc.to)

			if tc.wantErr {
				if !errors.Is(err, ErrInvalidTransition) {
					t.Fatalf("err = %v, want ErrInvalidTransition", err)
				}
				if task.Status != tc.from {
					t.Fatalf("status changed to %s after a rejected transition", task.Status)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if task.Status != tc.to {
				t.Fatalf("status = %s, want %s", task.Status, tc.to)
			}
		})
	}
}
