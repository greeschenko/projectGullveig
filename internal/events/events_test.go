package events

import (
	"testing"
	"time"
)

func TestPublishSubscribe(t *testing.T) {
	b := NewBus(10)
	ch, unsub := b.Subscribe()
	defer unsub()

	b.Publish(Event{Type: "bot.started", Data: map[string]any{"id": "bot-1"}})

	select {
	case e := <-ch:
		if e.Type != "bot.started" {
			t.Fatalf("type = %q", e.Type)
		}
		if e.Time.IsZero() {
			t.Error("time should be set")
		}
		if e.Data["id"] != "bot-1" {
			t.Errorf("data id = %v", e.Data["id"])
		}
	case <-time.After(time.Second):
		t.Fatal("no event received")
	}
}

func TestMultipleSubscribers(t *testing.T) {
	b := NewBus(10)
	ch1, u1 := b.Subscribe()
	ch2, u2 := b.Subscribe()
	defer u1()
	defer u2()

	b.Publish(Event{Type: "x"})

	for i, ch := range []<-chan Event{ch1, ch2} {
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatalf("subscriber %d got no event", i)
		}
	}
}

func TestRecentCaps(t *testing.T) {
	b := NewBus(3)
	for i := 0; i < 5; i++ {
		b.Publish(Event{Type: "e"})
	}
	recent := b.Recent()
	if len(recent) != 3 {
		t.Fatalf("recent len = %d, want 3", len(recent))
	}
}

func TestUnsubscribe(t *testing.T) {
	b := NewBus(10)
	ch, unsub := b.Subscribe()
	unsub()
	// publishing after unsubscribe must not panic; channel is closed
	b.Publish(Event{Type: "x"})
	if _, ok := <-ch; ok {
		t.Error("channel should be closed after unsubscribe")
	}
}

func TestSlowSubscriberDoesNotBlock(t *testing.T) {
	b := NewBus(10)
	_, unsub := b.Subscribe() // never read
	defer unsub()

	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			b.Publish(Event{Type: "x"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("publish blocked on slow subscriber")
	}
}
