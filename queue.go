package main

import (
	"context"
	"sync"
)

type job struct {
	user int64
	run  func(context.Context)
}

type jobQueue struct {
	mu      sync.Mutex
	pending []job
	wake    chan struct{}
	active  int64
	cancel  context.CancelFunc
}

func (q *jobQueue) init() { q.wake = make(chan struct{}, 1) }

func (q *jobQueue) add(j job) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) >= 32 {
		return false
	}
	q.pending = append(q.pending, j)
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return true
}

func (q *jobQueue) stop(user int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.active == user {
		q.cancel()
	}
	keep := q.pending[:0]
	for _, j := range q.pending {
		if j.user != user {
			keep = append(keep, j)
		}
	}
	clear(q.pending[len(keep):])
	q.pending = keep
}

func (q *jobQueue) work(ctx context.Context) error {
	for ctx.Err() == nil {
		q.mu.Lock()
		if len(q.pending) == 0 {
			q.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-q.wake:
				continue
			}
		}
		j := q.pending[0]
		q.pending[0] = job{}
		q.pending = q.pending[1:]
		c, cancel := context.WithCancel(ctx)
		q.active, q.cancel = j.user, cancel
		q.mu.Unlock()
		j.run(c)
		cancel()
		q.mu.Lock()
		q.active, q.cancel = 0, nil
		q.mu.Unlock()
	}
	return ctx.Err()
}

func (q *jobQueue) snapshot(user int64) (bool, int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	pending := 0
	for _, j := range q.pending {
		if j.user == user {
			pending++
		}
	}
	return q.active == user, pending
}
