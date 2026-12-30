package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Events tells the open pages what changes (server-sent events).
type Events struct {
	mu   sync.Mutex
	subs map[chan []byte]struct{}
}

func NewEvents() *Events { return &Events{subs: map[chan []byte]struct{}{}} }

func (e *Events) Send(kind string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	msg := fmt.Appendf(nil, "event: %s\ndata: %s\n\n", kind, b)
	e.mu.Lock()
	defer e.mu.Unlock()
	for c := range e.subs {
		select {
		case c <- msg:
		default: // it doesn't keep up: it's cut off, and the page connects and loads everything again
			delete(e.subs, c)
			close(c)
		}
	}
}

func (e *Events) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c := make(chan []byte, 256)
	e.mu.Lock()
	e.subs[c] = struct{}{}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.subs, c)
		e.mu.Unlock()
	}()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	out := http.NewResponseController(w)
	fmt.Fprint(w, "retry: 2000\nevent: hello\ndata: {}\n\n")
	_ = out.Flush()
	beat := time.NewTicker(25 * time.Second)
	defer beat.Stop()
	for {
		var msg []byte
		select {
		case <-r.Context().Done():
			return
		case m, ok := <-c:
			if !ok {
				return
			}
			msg = m
		case <-beat.C:
			msg = []byte(": still here\n\n")
		}
		if _, err := w.Write(msg); err != nil || out.Flush() != nil {
			return
		}
	}
}
