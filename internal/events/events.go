package events

import (
	"sync"
	"time"
)

// Event is a single change notification published on the bus.
type Event struct {
	Type string         `json:"type"`
	Time time.Time      `json:"time"`
	Data map[string]any `json:"data,omitempty"`
}

// Bus is an in-process publish/subscribe hub with a bounded recent-events
// buffer. Publishing never blocks: slow subscribers drop events.
type Bus struct {
	mu     sync.Mutex
	subs   map[int]chan Event
	nextID int
	ring   []Event
	cap    int
}

func NewBus(ringSize int) *Bus {
	if ringSize <= 0 {
		ringSize = 100
	}
	return &Bus{subs: make(map[int]chan Event), cap: ringSize}
}

// Publish sends e to all current subscribers (dropping for full buffers) and
// records it in the recent-events ring.
func (b *Bus) Publish(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if e.Time.IsZero() {
		e.Time = time.Now()
	}

	b.ring = append(b.ring, e)
	if len(b.ring) > b.cap {
		trimmed := make([]Event, b.cap)
		copy(trimmed, b.ring[len(b.ring)-b.cap:])
		b.ring = trimmed
	}

	for _, ch := range b.subs {
		select {
		case ch <- e:
		default:
		}
	}
}

// Subscribe returns a channel of events and an unsubscribe function.
func (b *Bus) Subscribe() (<-chan Event, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	id := b.nextID
	b.nextID++
	ch := make(chan Event, 16)
	b.subs[id] = ch
	return ch, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if c, ok := b.subs[id]; ok {
			delete(b.subs, id)
			close(c)
		}
	}
}

// Recent returns a copy of the recent-events ring (oldest first).
func (b *Bus) Recent() []Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Event, len(b.ring))
	copy(out, b.ring)
	return out
}
