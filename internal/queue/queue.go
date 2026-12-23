// Package queue is a deduplicating, rate-limited work queue in the style of
// client-go's workqueue.
//
// A key that is added while it is already waiting is stored once. A key that
// is added while a worker is processing it is marked dirty and processed again
// after Done, so no update is lost and one key never runs on two workers.
package queue

import (
	"sync"
	"time"
)

type Queue struct {
	mu         sync.Mutex
	cond       *sync.Cond
	items      []string
	waiting    map[string]bool // in items
	processing map[string]bool
	dirty      map[string]bool // re-added while processing
	failures   map[string]int
	shutdown   bool

	BaseDelay time.Duration
	MaxDelay  time.Duration
}

func New() *Queue {
	q := &Queue{
		waiting:    map[string]bool{},
		processing: map[string]bool{},
		dirty:      map[string]bool{},
		failures:   map[string]int{},
		BaseDelay:  200 * time.Millisecond,
		MaxDelay:   60 * time.Second,
	}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *Queue) Add(key string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.shutdown {
		return
	}
	if q.processing[key] {
		q.dirty[key] = true
		return
	}
	if q.waiting[key] {
		return
	}
	q.waiting[key] = true
	q.items = append(q.items, key)
	q.cond.Signal()
}

// AddAfter adds key once d has passed.
func (q *Queue) AddAfter(key string, d time.Duration) {
	if d <= 0 {
		q.Add(key)
		return
	}
	time.AfterFunc(d, func() { q.Add(key) })
}

// AddRateLimited re-adds key with exponential backoff per key.
func (q *Queue) AddRateLimited(key string) {
	q.mu.Lock()
	n := q.failures[key]
	q.failures[key] = n + 1
	q.mu.Unlock()
	q.AddAfter(key, q.backoff(n))
}

func (q *Queue) backoff(n int) time.Duration {
	d := q.BaseDelay
	for i := 0; i < n && d < q.MaxDelay; i++ {
		d *= 2
	}
	if d > q.MaxDelay {
		d = q.MaxDelay
	}
	return d
}

// Forget clears the failure count after a successful reconcile.
func (q *Queue) Forget(key string) {
	q.mu.Lock()
	delete(q.failures, key)
	q.mu.Unlock()
}

// Get blocks until a key is ready. ok is false after ShutDown.
func (q *Queue) Get() (key string, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.items) == 0 && !q.shutdown {
		q.cond.Wait()
	}
	if len(q.items) == 0 {
		return "", false
	}
	key, q.items = q.items[0], q.items[1:]
	delete(q.waiting, key)
	q.processing[key] = true
	return key, true
}

// Done marks key finished. If it was added again meanwhile, it is queued.
func (q *Queue) Done(key string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.processing, key)
	if q.dirty[key] {
		delete(q.dirty, key)
		if !q.waiting[key] && !q.shutdown {
			q.waiting[key] = true
			q.items = append(q.items, key)
			q.cond.Signal()
		}
	}
}

func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

func (q *Queue) ShutDown() {
	q.mu.Lock()
	q.shutdown = true
	q.mu.Unlock()
	q.cond.Broadcast()
}
