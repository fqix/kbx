package devnet

import (
	"context"
	"sync"
	"time"
)

// memo remembers what was loaded from the cluster. Whoever needs the same
// value at the same time waits for one request, and gets its error too.
type memo[K comparable, V any] struct {
	load func(context.Context, K) (V, error)

	mu      sync.Mutex
	entries map[K]*memoEntry[V]
}

type memoEntry[V any] struct {
	value   V
	at      time.Time    // when loading it began; zero when it never succeeded
	loading *memoLoad[V] // nil when no request runs
}

type memoLoad[V any] struct {
	done  chan struct{}
	value V
	err   error
}

// get returns the value for key if it is not older than maxAge allows, or
// loads it. Loading goes on when ctx ends: see listTimeout.
func (m *memo[K, V]) get(ctx context.Context, key K, maxAge func(V) time.Duration) (V, error) {
	m.mu.Lock()
	e := m.entries[key]
	if e == nil {
		if m.entries == nil {
			m.entries = map[K]*memoEntry[V]{}
		}
		for k, old := range m.entries { // what nobody has asked for in a while
			if old.loading == nil && time.Since(old.at) > ownerFor {
				delete(m.entries, k)
			}
		}
		e = &memoEntry[V]{}
		m.entries[key] = e
	}
	if !e.at.IsZero() && time.Since(e.at) < maxAge(e.value) {
		defer m.mu.Unlock()
		return e.value, nil
	}
	l := e.loading
	if l == nil {
		l = &memoLoad[V]{done: make(chan struct{})}
		e.loading = l
		go func() {
			lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), listTimeout)
			defer cancel()
			at := time.Now()
			l.value, l.err = m.load(lctx, key)
			m.mu.Lock()
			if l.err == nil {
				e.value, e.at = l.value, at
			}
			e.loading = nil
			m.mu.Unlock()
			close(l.done)
		}()
	}
	m.mu.Unlock()
	select {
	case <-l.done:
		return l.value, l.err
	case <-ctx.Done():
		var none V
		return none, ctx.Err()
	}
}
