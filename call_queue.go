package seatify

import (
	"context"
	"sync"
)

// A mutex gives no order to the calls that wait for it, and it ignores the end of a context.
type callQueue struct {
	mu   sync.Mutex
	last chan struct{}
}

// Each turn must end with leave or giveUp. Otherwise, the later calls wait forever.
type turn struct {
	previous <-chan struct{}
	finished chan struct{}
}

func (q *callQueue) reserve() turn {
	q.mu.Lock()
	defer q.mu.Unlock()

	previous := q.last
	if previous == nil {
		previous = make(chan struct{})
		close(previous)
	}
	q.last = make(chan struct{})

	return turn{previous: previous, finished: q.last}
}

func (q *callQueue) enter(ctx context.Context) (turn, error) {
	t := q.reserve()
	if err := t.wait(ctx); err != nil {
		t.giveUp()
		return turn{}, err
	}

	return t, nil
}

func (t turn) wait(ctx context.Context) error {
	// A call whose context has already ended still runs when no other call runs. A stop can then store
	// its time.
	select {
	case <-t.previous:
		return nil
	default:
	}

	select {
	case <-t.previous:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t turn) leave() {
	close(t.finished)
}

func (t turn) giveUp() {
	go func() {
		<-t.previous
		t.leave()
	}()
}
