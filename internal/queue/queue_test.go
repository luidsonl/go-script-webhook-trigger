package queue_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hookd/internal/queue"
)

func recvTimeout(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout waiting for %s", msg)
	}
}

func TestQueueFIFOExecutesJobs(t *testing.T) {
	q := queue.New(1, 10)
	q.Start(context.Background())

	var (
		mu    sync.Mutex
		order []string
		wg    sync.WaitGroup
	)

	for _, id := range []string{"a", "b", "c", "d"} {
		wg.Add(1)
		jobID := id
		if err := q.Enqueue(queue.Job{ID: jobID, HookName: "h", Run: func(context.Context) {
			mu.Lock()
			order = append(order, jobID)
			mu.Unlock()
			wg.Done()
		}}); err != nil {
			t.Fatalf("Enqueue(%s): %v", jobID, err)
		}
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	recvTimeout(t, done, "jobs to complete")
	q.Stop()

	mu.Lock()
	defer mu.Unlock()
	want := []string{"a", "b", "c", "d"}
	if len(order) != len(want) {
		t.Fatalf("order len = %d, want %d (%v)", len(order), len(want), order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order[%d] = %q, want %q (full=%v)", i, order[i], want[i], order)
		}
	}
}

func TestQueueWorkers1Serializes(t *testing.T) {
	q := queue.New(1, 10)
	q.Start(context.Background())

	started1 := make(chan struct{})
	release1 := make(chan struct{})
	started2 := make(chan struct{})
	done2 := make(chan struct{})

	var active int32
	var maxActive int32

	record := func() {
		n := atomic.AddInt32(&active, 1)
		for {
			m := atomic.LoadInt32(&maxActive)
			if n <= m || atomic.CompareAndSwapInt32(&maxActive, m, n) {
				break
			}
		}
	}
	unrecord := func() { atomic.AddInt32(&active, -1) }

	if err := q.Enqueue(queue.Job{ID: "job-1", HookName: "h", Run: func(context.Context) {
		record()
		close(started1)
		<-release1
		unrecord()
	}}); err != nil {
		t.Fatalf("Enqueue job-1: %v", err)
	}

	if err := q.Enqueue(queue.Job{ID: "job-2", HookName: "h", Run: func(context.Context) {
		record()
		close(started2)
		unrecord()
		close(done2)
	}}); err != nil {
		t.Fatalf("Enqueue job-2: %v", err)
	}

	recvTimeout(t, started1, "job-1 to start")

	// While job-1 is blocked, job-2 must not start (workers=1).
	select {
	case <-started2:
		t.Fatalf("job-2 started while job-1 was still running; jobs were not serialized")
	case <-time.After(200 * time.Millisecond):
		// expected: job-2 still queued
	}

	close(release1)
	recvTimeout(t, started2, "job-2 to start after job-1 released")
	recvTimeout(t, done2, "job-2 to finish")
	q.Stop()

	if got := atomic.LoadInt32(&maxActive); got != 1 {
		t.Fatalf("max active workers = %d, want 1", got)
	}
}

func TestQueueWorkersMoreThanOneAllowsConcurrency(t *testing.T) {
	q := queue.New(2, 10)
	q.Start(context.Background())

	started1 := make(chan struct{})
	started2 := make(chan struct{})
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)

	for i, started := range []chan struct{}{started1, started2} {
		jobID := string(rune('a' + i))
		s := started
		if err := q.Enqueue(queue.Job{ID: jobID, HookName: "h", Run: func(context.Context) {
			close(s)
			<-release
			wg.Done()
		}}); err != nil {
			t.Fatalf("Enqueue %s: %v", jobID, err)
		}
	}

	// Both should start while the other is still blocked, proving concurrency.
	recvTimeout(t, started1, "job-1 to start")
	recvTimeout(t, started2, "job-2 to start concurrently")

	close(release)

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	recvTimeout(t, done, "jobs to finish")
	q.Stop()
}

func TestQueueStopDrainsQueuedJobs(t *testing.T) {
	q := queue.New(1, 10)
	q.Start(context.Background())

	started1 := make(chan struct{})
	release1 := make(chan struct{})

	var (
		mu  sync.Mutex
		ran []string
	)
	record := func(id string) {
		mu.Lock()
		ran = append(ran, id)
		mu.Unlock()
	}

	// Job 1 blocks so we can queue others behind it.
	if err := q.Enqueue(queue.Job{ID: "job-1", HookName: "h", Run: func(context.Context) {
		close(started1)
		<-release1
		record("job-1")
	}}); err != nil {
		t.Fatalf("Enqueue job-1: %v", err)
	}

	recvTimeout(t, started1, "job-1 to start")

	for _, id := range []string{"job-2", "job-3"} {
		jobID := id
		if err := q.Enqueue(queue.Job{ID: jobID, HookName: "h", Run: func(context.Context) {
			record(jobID)
		}}); err != nil {
			t.Fatalf("Enqueue %s: %v", jobID, err)
		}
	}

	stopDone := make(chan struct{})
	go func() {
		q.Stop()
		close(stopDone)
	}()

	// Stop should be waiting for drain while job-1 is blocked.
	select {
	case <-stopDone:
		t.Fatalf("Stop returned before blocked job was released")
	case <-time.After(100 * time.Millisecond):
		// expected
	}

	close(release1)
	recvTimeout(t, stopDone, "Stop to return after draining")

	mu.Lock()
	defer mu.Unlock()
	want := []string{"job-1", "job-2", "job-3"}
	if len(ran) != len(want) {
		t.Fatalf("ran = %v, want %v", ran, want)
	}
	for i := range want {
		if ran[i] != want[i] {
			t.Fatalf("ran[%d]=%q want %q (full=%v)", i, ran[i], want[i], ran)
		}
	}
}

func TestQueueEnqueueAfterStopReturnsErrQueueClosed(t *testing.T) {
	q := queue.New(1, 10)
	q.Start(context.Background())
	q.Stop()

	err := q.Enqueue(queue.Job{ID: "late", HookName: "h", Run: func(context.Context) {}})
	if !errors.Is(err, queue.ErrQueueClosed) {
		t.Fatalf("Enqueue after Stop err = %v, want ErrQueueClosed", err)
	}
}

func TestQueueStopIsIdempotent(t *testing.T) {
	q := queue.New(2, 10)
	q.Start(context.Background())
	// Should not panic or deadlock on repeated Stop.
	done := make(chan struct{})
	go func() {
		q.Stop()
		q.Stop()
		close(done)
	}()
	recvTimeout(t, done, "second Stop to return")
}

func TestQueueEnqueueFullReturnsErrQueueFull(t *testing.T) {
	q := queue.New(1, 1)
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	q.Start(context.Background())
	if err := q.Enqueue(queue.Job{ID: "running", Run: func(context.Context) { started <- struct{}{}; <-block }}); err != nil {
		t.Fatalf("enqueue running: %v", err)
	}
	<-started
	// buffer size 1: this fills the buffer
	if err := q.Enqueue(queue.Job{ID: "buffered", Run: func(context.Context) {}}); err != nil {
		t.Fatalf("enqueue buffered: %v", err)
	}
	err := q.Enqueue(queue.Job{ID: "overflow", Run: func(context.Context) {}})
	if !errors.Is(err, queue.ErrQueueFull) {
		t.Fatalf("expected ErrQueueFull, got %v", err)
	}
	close(block)
	q.Stop()
}
