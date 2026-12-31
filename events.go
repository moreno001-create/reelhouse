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
	subs map[chan []byte]Person
}

func NewEvents() *Events { return &Events{subs: map[chan []byte]Person{}} }

// Send tells everyone with an account (what guests see only changes with a "video" or "gone").
func (e *Events) Send(kind string, v any) {
	e.SendEach(kind, func(p Person) any {
		if p.Guest && kind != "gone" {
			return nil
		}
		return v
	}, nil)
}

// SendEach tells each viewer what view gives for them. Someone it gives nothing for is told gone instead, when there is
// one: what they saw before may no longer be for them.
func (e *Events) SendEach(kind string, view func(Person) any, gone any) {
	pack := func(kind string, v any) []byte {
		b, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		return fmt.Appendf(nil, "event: %s\ndata: %s\n\n", kind, b)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for c, p := range e.subs {
		var msg []byte
		if v := view(p); v != nil {
			msg = pack(kind, v)
		} else if gone != nil {
			msg = pack("gone", gone)
		}
		if msg == nil {
			continue
		}
		select {
		case c <- msg:
		default: // it doesn't keep up: it's cut off, and the page connects and loads everything again
			delete(e.subs, c)
			close(c)
		}
	}
}

// Cut ends some viewers' connections: their pages connect again, and load what they may see now.
func (e *Events) Cut(which func(Person) bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for c, p := range e.subs {
		if which(p) {
			delete(e.subs, c)
			close(c)
		}
	}
}

// Serve tells one page. still says, once it's listening, whether p is still so: it may have been locked just before.
func (e *Events) Serve(w http.ResponseWriter, r *http.Request, p Person, still func() bool) {
	c := make(chan []byte, 256)
	e.mu.Lock()
	e.subs[c] = p
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.subs, c)
		e.mu.Unlock()
	}()
	if !still() {
		return
	}
	pour(w, r, c, "retry: 2000\nevent: hello\ndata: {}\n\n")
}

// pour sends first and then what comes in c, until the page goes away or c is closed.
func pour(w http.ResponseWriter, r *http.Request, c chan []byte, first string) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	out := http.NewResponseController(w)
	fmt.Fprint(w, first)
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
