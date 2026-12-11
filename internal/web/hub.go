package web

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/gorilla/websocket"

	"greeschenko/projectGullveig/internal/events"
)

// Hub streams bus events to connected WebSocket clients.
type Hub struct {
	bus      *events.Bus
	upgrader websocket.Upgrader
	done     chan struct{}
	closeOne sync.Once
}

func NewHub(bus *events.Bus) *Hub {
	return &Hub{
		bus: bus,
		// Localhost panel: allow any origin. Restrict if exposed remotely.
		upgrader: websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
		done:     make(chan struct{}),
	}
}

// Close stops all active WebSocket streams.
func (h *Hub) Close() { h.closeOne.Do(func() { close(h.done) }) }

// ServeWS upgrades the connection and streams recent + live events as JSON.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	ch, unsub := h.bus.Subscribe()

	go func() {
		defer conn.Close()
		defer unsub()

		// Send a snapshot of recent events first.
		for _, e := range h.bus.Recent() {
			if err := writeEvent(conn, e); err != nil {
				return
			}
		}
		for {
			select {
			case e, ok := <-ch:
				if !ok {
					return
				}
				if err := writeEvent(conn, e); err != nil {
					return
				}
			case <-h.done:
				return
			}
		}
	}()

	// Drain inbound frames to detect disconnects.
	go func() {
		defer conn.Close()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
}

func writeEvent(conn *websocket.Conn, e events.Event) error {
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return conn.WriteMessage(websocket.TextMessage, data)
}
