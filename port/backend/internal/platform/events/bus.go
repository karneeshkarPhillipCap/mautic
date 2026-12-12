// Package events is a typed, synchronous event bus.
//
// It replaces the Symfony event dispatcher for Go modules. Subscribers run in
// a fixed order: priority descending (higher runs first, as in Symfony), then
// registration order for equal priority. The event type is the Go type of the
// event value, so a subscriber gets a typed value and needs no cast.
package events

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
)

// ErrStopPropagation stops the dispatch without an error, like
// Symfony's Event::stopPropagation(). Dispatch returns nil when a
// subscriber returns it.
var ErrStopPropagation = errors.New("events: stop propagation")

type subscriber struct {
	owner    string
	priority int
	seq      uint64
	call     func(ctx context.Context, event any) error
}

// Bus holds subscribers per event type. The zero value is not usable; use New.
type Bus struct {
	mu     sync.RWMutex
	seq    uint64
	subs   map[reflect.Type][]subscriber
	frozen bool
}

// New returns an empty bus.
func New() *Bus {
	return &Bus{subs: make(map[reflect.Type][]subscriber)}
}

// Freeze stops new subscriptions. The app freezes the bus after wiring, so
// the subscriber list cannot change while requests run.
func (b *Bus) Freeze() {
	b.mu.Lock()
	b.frozen = true
	b.mu.Unlock()
}

// Subscribe adds fn for events of type E. owner names the module, for errors and for Subscribers.
func Subscribe[E any](b *Bus, owner string, priority int, fn func(ctx context.Context, event E) error) error {
	if fn == nil {
		return fmt.Errorf("events: nil subscriber for %s from %q", typeOf[E](), owner)
	}
	t := typeOf[E]()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.frozen {
		return fmt.Errorf("events: bus is frozen, %q cannot subscribe to %s", owner, t)
	}
	b.seq++
	s := subscriber{
		owner:    owner,
		priority: priority,
		seq:      b.seq,
		call: func(ctx context.Context, event any) error {
			return fn(ctx, event.(E))
		},
	}
	// Copy on write: a running Dispatch keeps its old slice untouched.
	list := append(slices.Clone(b.subs[t]), s)
	slices.SortStableFunc(list, func(x, y subscriber) int {
		if c := cmp.Compare(y.priority, x.priority); c != 0 {
			return c
		}
		return cmp.Compare(x.seq, y.seq)
	})
	b.subs[t] = list
	return nil
}

// Dispatch calls every subscriber of type E in order. It stops at the first
// error and returns it, wrapped with the owner name. ErrStopPropagation stops
// the dispatch and Dispatch returns nil.
func Dispatch[E any](ctx context.Context, b *Bus, event E) error {
	b.mu.RLock()
	list := b.subs[typeOf[E]()]
	b.mu.RUnlock()
	for _, s := range list {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.call(ctx, event); err != nil {
			if errors.Is(err, ErrStopPropagation) {
				return nil
			}
			return fmt.Errorf("event %s, subscriber from %q: %w", typeOf[E](), s.owner, err)
		}
	}
	return nil
}

// SubscriberInfo describes one subscriber, for debug output and tests.
type SubscriberInfo struct {
	Owner    string
	Priority int
}

// Subscribers returns the subscribers of type E in dispatch order.
func Subscribers[E any](b *Bus) []SubscriberInfo {
	b.mu.RLock()
	defer b.mu.RUnlock()
	list := b.subs[typeOf[E]()]
	out := make([]SubscriberInfo, len(list))
	for i, s := range list {
		out[i] = SubscriberInfo{Owner: s.owner, Priority: s.priority}
	}
	return out
}

func typeOf[E any]() reflect.Type {
	return reflect.TypeFor[E]()
}
