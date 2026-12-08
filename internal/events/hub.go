package events

import (
	"encoding/json"
	"sync"
	"time"
)

// Event represents a real-time Server-Sent Event broadcast to connected clients.
type Event struct {
	Type      string `json:"type"`
	Payload   any    `json:"payload,omitempty"`
	Timestamp int64  `json:"ts"`
}

// Hub is a lightweight non-blocking pub/sub broadcaster for SSE streams.
type Hub struct {
	mu      sync.RWMutex
	clients map[chan []byte]struct{}
}

// NewHub creates a new SSE event hub.
func NewHub() *Hub {
	return &Hub{
		clients: make(map[chan []byte]struct{}),
	}
}

// Subscribe registers a client channel and returns an unsubscribe function.
func (h *Hub) Subscribe() (<-chan []byte, func()) {
	ch := make(chan []byte, 64)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.mu.Unlock()

	return ch, func() {
		h.mu.Lock()
		if _, ok := h.clients[ch]; ok {
			delete(h.clients, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
}

// Publish serializes and sends an event to all subscribers without blocking slow consumers.
func (h *Hub) Publish(eventType string, payload any) {
	if h == nil {
		return
	}
	ev := Event{
		Type:      eventType,
		Payload:   payload,
		Timestamp: time.Now().UnixMilli(),
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}

	h.mu.RLock()
	for ch := range h.clients {
		select {
		case ch <- data:
		default:
			// Drop frame for congested consumer so server workers never block.
		}
	}
	h.mu.RUnlock()
}

// ClientCount returns the number of active SSE subscribers.
func (h *Hub) ClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}
