package pubsub

import (
	"context"
	"sync"
	"time"
)

const bufferSize = 64

// Broker fans out events through a bounded queue for each subscriber.
type Broker[T any] struct {
	mu       sync.RWMutex
	subs     map[*subscription[T]]struct{}
	done     chan struct{}
	capacity int
	key      func(Event[T]) string
}

type subscription[T any] struct {
	out      chan Event[T]
	queue    chan *queuedEvent[T]
	overflow func()
	mu       sync.Mutex
	pending  map[string]*queuedEvent[T]
}

type queuedEvent[T any] struct {
	event Event[T]
	key   string
}

func NewBroker[T any]() *Broker[T] {
	return NewBrokerWithOptions[T](bufferSize, 1000)
}

func NewBrokerWithOptions[T any](channelBufferSize, _ int) *Broker[T] {
	return &Broker[T]{
		subs:     make(map[*subscription[T]]struct{}),
		done:     make(chan struct{}),
		capacity: channelBufferSize,
	}
}

// NewCoalescingBroker replaces pending snapshots with the same non-empty
// key. Unkeyed events retain their original delivery order.
func NewCoalescingBroker[T any](key func(Event[T]) string) *Broker[T] {
	b := NewBroker[T]()
	b.key = key
	return b
}

func (b *Broker[T]) Shutdown() {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.done:
		return
	default:
		close(b.done)
	}
	for sub := range b.subs {
		close(sub.queue)
	}
	clear(b.subs)
}

func (b *Broker[T]) Subscribe(ctx context.Context) <-chan Event[T] {
	return b.subscribe(ctx, nil)
}

// SubscribeWithOverflow signals the first lost event so clients can resync.
func (b *Broker[T]) SubscribeWithOverflow(ctx context.Context) (<-chan Event[T], <-chan struct{}) {
	overflow := make(chan struct{})
	return b.subscribe(ctx, sync.OnceFunc(func() { close(overflow) })), overflow
}

func (b *Broker[T]) subscribe(ctx context.Context, overflow func()) <-chan Event[T] {
	b.mu.Lock()
	defer b.mu.Unlock()

	out := make(chan Event[T])
	select {
	case <-b.done:
		close(out)
		return out
	default:
	}

	sub := &subscription[T]{
		out:      out,
		queue:    make(chan *queuedEvent[T], b.capacity),
		overflow: overflow,
		pending:  make(map[string]*queuedEvent[T]),
	}
	b.subs[sub] = struct{}{}
	go func() {
		defer close(out)
		defer func() {
			b.mu.Lock()
			delete(b.subs, sub)
			b.mu.Unlock()
		}()
		sub.pump(ctx, b.done)
	}()
	return out
}

func (b *Broker[T]) GetSubscriberCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}

func (b *Broker[T]) Publish(t EventType, payload T) {
	event := Event[T]{Type: t, Payload: payload}
	var key string
	if b.key != nil {
		key = b.key(event)
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for sub := range b.subs {
		sub.publish(event, key)
	}
}

// PublishMustDeliver waits briefly for space for a terminal event. A
// subscriber that still cannot keep up gets the same overflow signal.
func (b *Broker[T]) PublishMustDeliver(ctx context.Context, t EventType, payload T) {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	b.mu.RLock()
	defer b.mu.RUnlock()
	item := &queuedEvent[T]{event: Event[T]{Type: t, Payload: payload}}
	for sub := range b.subs {
		select {
		case sub.queue <- item:
			continue
		default:
		}
		select {
		case sub.queue <- item:
		case <-ctx.Done():
			if sub.overflow != nil {
				sub.overflow()
			}
		}
	}
}

func (s *subscription[T]) publish(event Event[T], key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing := s.pending[key]; existing != nil {
		existing.event = event
		return
	}
	item := &queuedEvent[T]{event: event, key: key}
	select {
	case s.queue <- item:
		if key != "" {
			s.pending[key] = item
		}
	default:
		if s.overflow != nil {
			s.overflow()
		}
	}
}

func (s *subscription[T]) pump(ctx context.Context, done <-chan struct{}) {
	var drain <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case item, ok := <-s.queue:
			if !ok {
				return
			}
			s.mu.Lock()
			event := item.event
			delete(s.pending, item.key)
			s.mu.Unlock()
			select {
			case s.out <- event:
				continue
			case <-ctx.Done():
				return
			case <-done:
				timer := time.NewTimer(100 * time.Millisecond)
				defer timer.Stop()
				drain = timer.C
				done = nil
			case <-drain:
				return
			}
			select {
			case s.out <- event:
			case <-ctx.Done():
				return
			case <-drain:
				return
			}
		}
	}
}
