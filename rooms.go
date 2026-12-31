package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Watching together: a room is one video that plays at the same moment for everyone in it, with a small chat. Rooms are
// only in memory: one ends a while after the last person left, or when the program stops.

type room struct {
	ID, Video, By, Shown string
	state                roomState
	set                  time.Time // when state was true
	people               map[chan []byte]Person
	talk                 []line
}

type roomState struct {
	Playing bool    `json:"playing"`
	At      float64 `json:"at"`
	Speed   float64 `json:"speed"`
	// Who set it, and the number their page gave it, so that page knows its own changes when they come back.
	Page string `json:"page,omitempty"`
	N    int    `json:"n,omitempty"`
	By   string `json:"by,omitempty"`
}

type line struct {
	Who   string    `json:"who"`
	Shown string    `json:"shown"`
	Text  string    `json:"text"`
	When  time.Time `json:"when"`
}

const (
	maxRooms  = 50
	roomEmpty = 2 * time.Minute
)

var errNoRoom = problem{http.StatusNotFound, "that watch-together has ended"}

// now is where the video is at this moment.
func (r *room) now() roomState {
	s := r.state
	if s.Playing {
		s.At += time.Since(r.set).Seconds() * s.Speed
	}
	return s
}

// names lists who is in it, each once.
func (r *room) names() []string {
	seen, out := map[string]bool{}, []string{}
	for _, p := range r.people {
		if !seen[p.Name] {
			seen[p.Name] = true
			out = append(out, p.Shown)
		}
	}
	slices.Sort(out)
	return out
}

func (r *room) send(kind string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	msg := fmt.Appendf(nil, "event: %s\ndata: %s\n\n", kind, b)
	for c := range r.people {
		select {
		case c <- msg:
		default: // it doesn't keep up: it's cut off, and connects again
			delete(r.people, c)
			close(c)
		}
	}
}

// roomFor is what someone gets to know about a room, nil for nothing (called with the lock held).
func (l *Library) roomFor(r *room, p Person) any {
	if v := l.videos[r.Video]; p.Guest || v == nil || v.Deleted != nil || !v.seenBy(p) {
		return nil
	}
	return map[string]any{"id": r.ID, "video": r.Video, "by": r.By, "shown": r.Shown, "people": r.names()}
}

func (l *Library) roomsFor(p Person) []any {
	out := []any{}
	for _, r := range l.rooms {
		if x := l.roomFor(r, p); x != nil && len(r.people) > 0 {
			out = append(out, x)
		}
	}
	return out
}

func (l *Library) tellRoom(r *room) {
	l.events.SendEach("room", func(p Person) any { return l.roomFor(r, p) }, nil)
}

func (l *Library) endRoom(r *room) {
	for c := range r.people {
		delete(r.people, c)
		close(c)
	}
	delete(l.rooms, r.ID)
	l.events.Send("gone", map[string]string{"room": r.ID})
}

// closeLater ends a room nobody comes back to.
func (l *Library) closeLater(r *room) {
	time.AfterFunc(roomEmpty, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.rooms[r.ID] == r && len(r.people) == 0 {
			l.endRoom(r)
		}
	})
}

func (s *Server) startRoom(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.watchable(r, p)
	if err != nil {
		return err
	}
	if v.Result == nil || v.Deleted != nil {
		return errors.New("the video has to be ready first")
	}
	if v.Hidden {
		return errors.New("a hidden video can't be watched together")
	}
	var in struct{ At float64 }
	if err := read(w, r, &in); err != nil {
		return err
	}
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.rooms) >= maxRooms {
		return errors.New("too many people are watching together already")
	}
	x := &room{ID: newID(), Video: v.ID, By: p.Name, Shown: p.Shown, state: roomState{At: min(max(0, in.At), v.Result.Duration), Speed: 1}, set: time.Now(), people: map[chan []byte]Person{}}
	l.rooms[x.ID] = x
	l.closeLater(x)
	l.notify(l.videos[v.ID], "together", p.Name, p.Shown+" is watching “"+v.Title+"” and you can join", "#/v/"+v.ID+"/t/"+x.ID, nil)
	reply(w, http.StatusCreated, l.roomFor(x, p))
	return nil
}

// inRoom finds a room p may be in (called with the lock held).
func (l *Library) inRoom(id string, p Person) (*room, error) {
	r := l.rooms[id]
	if r == nil || l.roomFor(r, p) == nil {
		return nil, errNoRoom
	}
	return r, nil
}

// roomEvents is someone being in a room, for as long as the connection lasts.
func (s *Server) roomEvents(w http.ResponseWriter, r *http.Request, p Person) error {
	l := s.lib
	l.mu.Lock()
	x, err := l.inRoom(r.PathValue("id"), p)
	if err != nil {
		l.mu.Unlock()
		return err
	}
	c := make(chan []byte, 64)
	hello, _ := json.Marshal(map[string]any{"state": x.now(), "talk": x.talk, "video": x.Video})
	x.people[c] = p
	x.send("people", x.names())
	l.tellRoom(x)
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(x.people, c)
		if l.rooms[x.ID] != x {
			return
		}
		x.send("people", x.names())
		if len(x.people) > 0 {
			l.tellRoom(x)
			return
		}
		// Nobody is in it now: it no longer pretends to play, and isn't offered.
		x.state = x.now()
		x.state.Playing, x.set = false, time.Now()
		l.events.Send("gone", map[string]string{"room": x.ID})
		l.closeLater(x)
	}()
	pour(w, r, c, fmt.Sprintf("retry: 2000\nevent: hello\ndata: %s\n\n", hello))
	return nil
}

func (s *Server) roomSet(w http.ResponseWriter, r *http.Request, p Person) error {
	var in roomState
	if err := read(w, r, &in); err != nil {
		return err
	}
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	x, err := l.inRoom(r.PathValue("id"), p)
	if err != nil {
		return err
	}
	length := 0.0
	if v := l.videos[x.Video]; v.Result != nil {
		length = v.Result.Duration
	}
	if in.Speed < 0.25 || in.Speed > 4 {
		in.Speed = 1
	}
	if in.Page != "" && in.Page == x.state.Page && in.N < x.state.N { // quick changes can come in out of order
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	in.At, in.By, in.Page = min(max(0, in.At), length), p.Shown, clip(in.Page, 40)
	x.state, x.set = in, time.Now()
	x.send("state", x.state)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) roomSay(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct{ Text string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	text := strings.TrimSpace(clip(in.Text, 500))
	if text == "" {
		return errors.New("write something first")
	}
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	x, err := l.inRoom(r.PathValue("id"), p)
	if err != nil {
		return err
	}
	t := line{p.Name, p.Shown, text, time.Now()}
	if x.talk = append(x.talk, t); len(x.talk) > 200 {
		x.talk = slices.Clone(x.talk[1:])
	}
	x.send("say", t)
	w.WriteHeader(http.StatusNoContent)
	return nil
}
