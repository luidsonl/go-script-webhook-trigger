package queue

import (
	"context"
	"errors"
	"sync"
)

var ErrQueueClosed = errors.New("queue is not accepting jobs")

type Job struct {
	ID       string
	HookName string
	Run      func(context.Context)
}

type Queue struct {
	ch      chan Job
	wg      sync.WaitGroup
	mu      sync.Mutex
	closed  bool
	workers int
}

func New(workers int, buffer int) *Queue {
	if workers < 1 {
		workers = 1
	}
	if buffer < 1 {
		buffer = 100
	}
	return &Queue{ch: make(chan Job, buffer), workers: workers}
}

func (q *Queue) Start(ctx context.Context) {
	for i := 0; i < q.workers; i++ {
		q.wg.Add(1)
		go func() {
			defer q.wg.Done()
			for job := range q.ch {
				// If shutdown context is canceled, still run queued jobs? we prefer draining.
				// Use a non-canceled context if caller canceled; runner may still use its own timeout.
				runCtx := ctx
				if ctx.Err() != nil {
					runCtx = context.Background()
				}
				job.Run(runCtx)
			}
		}()
	}
}

var ErrQueueFull = errors.New("queue is full")

func (q *Queue) Enqueue(job Job) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return ErrQueueClosed
	}
	select {
	case q.ch <- job:
		return nil
	default:
		return ErrQueueFull
	}
}

// Stop stops accepting new jobs and waits for queued/running jobs to finish.
// Callers should stop producers first (e.g. shutdown HTTP server) to avoid enqueue races.
func (q *Queue) Stop() {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		q.wg.Wait()
		return
	}
	q.closed = true
	close(q.ch)
	q.mu.Unlock()
	q.wg.Wait()
}

func (q *Queue) Workers() int { return q.workers }
