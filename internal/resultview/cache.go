package resultview

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// Cache keeps the views computed lately, so the pages of one view, and its
// export, read the stored result once instead of once each. A result is
// immutable under its key, so an entry never goes stale, only old; who may see
// the result is checked by the caller before it asks.
type Cache struct {
	ttl        time.Duration
	maxEntries int
	slots      chan struct{}
	group      singleflight.Group

	mu      sync.Mutex
	entries map[string]*cached
}

type cached struct {
	view *View
	at   time.Time
}

// NewCache keeps at most maxEntries views for ttl, and computes at most
// concurrent of them at a time; a request waits for its turn, or its context.
func NewCache(maxEntries, concurrent int, ttl time.Duration) *Cache {
	return &Cache{
		ttl:        ttl,
		maxEntries: max(1, maxEntries),
		slots:      make(chan struct{}, max(1, concurrent)),
		entries:    map[string]*cached{},
	}
}

// Get returns the view for key, computing it with compute when it is not kept.
// Callers asking for the same key at once share one computation, run for them
// all: it is not cancelled when one of them goes away. A nil Cache keeps
// nothing and computes every time.
func (c *Cache) Get(ctx context.Context, key string, compute func(context.Context) (*View, error)) (*View, error) {
	if c == nil {
		return compute(ctx)
	}
	if view := c.lookup(key); view != nil {
		return view, nil
	}
	result := c.group.DoChan(key, func() (any, error) {
		if view := c.lookup(key); view != nil {
			return view, nil
		}
		// The computation outlives the request that started it, which others
		// may be waiting on; it ends with the work, not with that request.
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		select {
		case c.slots <- struct{}{}:
			defer func() { <-c.slots }()
		case <-work.Done():
			return nil, work.Err()
		}
		view, err := compute(work)
		if err != nil {
			return nil, err
		}
		c.store(key, view)
		return view, nil
	})
	select {
	case r := <-result:
		if r.Err != nil {
			return nil, r.Err
		}
		view, ok := r.Val.(*View)
		if !ok {
			return nil, errors.New("result view: unexpected cache value")
		}
		return view, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *Cache) lookup(key string) *View {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil
	}
	if time.Since(entry.at) > c.ttl {
		delete(c.entries, key)
		return nil
	}
	return entry.view
}

func (c *Cache) store(key string, view *View) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for k, entry := range c.entries {
		if now.Sub(entry.at) > c.ttl {
			delete(c.entries, k)
		}
	}
	for len(c.entries) >= c.maxEntries {
		oldest, at := "", now
		for k, entry := range c.entries {
			if entry.at.Before(at) || oldest == "" {
				oldest, at = k, entry.at
			}
		}
		delete(c.entries, oldest)
	}
	c.entries[key] = &cached{view: view, at: now}
}
