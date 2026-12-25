package queue

import (
	"context"
	"testing"
	"time"
)

func TestQueue(t *testing.T) {
	q := New()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	started := make(chan struct{})
	q.Add(1, func(c context.Context) { close(started); <-c.Done() })
	q.Add(1, func(context.Context) { t.Error("canceled job ran") })
	q.Add(2, func(context.Context) { cancel() })
	done := make(chan error, 1)
	go func() { done <- q.Run(ctx) }()
	select {
	case <-started:
		q.Stop(1)
	case <-ctx.Done():
		t.Fatal("worker stalled")
	}
	if err := <-done; err != context.Canceled {
		t.Fatal(err)
	}
}
