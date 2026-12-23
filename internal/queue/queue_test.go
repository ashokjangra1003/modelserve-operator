package queue

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDeduplicatesWaitingKeys(t *testing.T) {
	q := New()
	q.Add("a")
	q.Add("a")
	q.Add("b")
	if q.Len() != 2 {
		t.Fatalf("len = %d, want 2", q.Len())
	}
}

func TestKeyAddedWhileProcessingRunsAgainAfterDone(t *testing.T) {
	q := New()
	q.Add("a")
	k, _ := q.Get()
	q.Add("a") // update arrives while a worker holds "a"
	if q.Len() != 0 {
		t.Fatal("key must not be handed to a second worker while processing")
	}
	q.Done(k)
	if q.Len() != 1 {
		t.Fatal("key should be queued again after Done")
	}
}

func TestOneKeyNeverRunsOnTwoWorkersAtOnce(t *testing.T) {
	q := New()
	var running, maxRunning, processed atomic.Int32
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				k, ok := q.Get()
				if !ok {
					return
				}
				n := running.Add(1)
				for {
					m := maxRunning.Load()
					if n <= m || maxRunning.CompareAndSwap(m, n) {
						break
					}
				}
				time.Sleep(time.Millisecond)
				running.Add(-1)
				processed.Add(1)
				q.Done(k)
			}
		}()
	}
	for i := 0; i < 200; i++ {
		q.Add("same-key")
	}
	time.Sleep(200 * time.Millisecond)
	q.ShutDown()
	wg.Wait()
	if maxRunning.Load() != 1 {
		t.Fatalf("same key ran on %d workers at once", maxRunning.Load())
	}
	if processed.Load() == 0 {
		t.Fatal("nothing processed")
	}
}

func TestBackoffDoublesAndCaps(t *testing.T) {
	q := New()
	q.BaseDelay, q.MaxDelay = 100*time.Millisecond, time.Second
	want := []time.Duration{100, 200, 400, 800, 1000, 1000}
	for i, w := range want {
		if got := q.backoff(i); got != w*time.Millisecond {
			t.Fatalf("backoff(%d) = %v, want %v", i, got, w*time.Millisecond)
		}
	}
}

func TestShutDownUnblocksGet(t *testing.T) {
	q := New()
	done := make(chan bool)
	go func() { _, ok := q.Get(); done <- ok }()
	time.Sleep(10 * time.Millisecond)
	q.ShutDown()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("Get returned ok after ShutDown")
		}
	case <-time.After(time.Second):
		t.Fatal("Get still blocked after ShutDown")
	}
}
