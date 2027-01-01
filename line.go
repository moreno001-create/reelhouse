package main

import (
	"errors"
	"net/http"
	"slices"
	"time"
)

// The line: what's converted and made of videos, one after another. Here it's stopped and started as a whole, and kept
// for the night.

const wasStopped = "Converting was stopped."

// Night are the hours the heavy work is done in, on the server's clock: from 22 to 7, say.
type Night struct {
	From int `json:"from"`
	To   int `json:"to"`
}

func (n *Night) has(hour int) bool {
	if n.From < n.To {
		return hour >= n.From && hour < n.To
	}
	return hour >= n.From || hour < n.To
}

func (l *Library) night() *Night {
	l.setMu.Lock()
	defer l.setMu.Unlock()
	return l.settings.Night
}

// resting says whether the heavy work waits for the night now.
func (l *Library) resting() bool {
	n := l.night()
	return n != nil && !n.has(l.clock().Hour())
}

const restLook = time.Minute // how often it's looked whether the night began

// nextInLine takes the next video to convert, "" when there's none or they wait for the night. What's copied in a moment,
// or was asked for now, doesn't wait (called with the lock held).
func (l *Library) nextInLine() string {
	at := 0
	if len(l.queue) > 0 && l.resting() {
		at = slices.IndexFunc(l.queue, func(id string) bool { v := l.videos[id]; return l.now[id] || v != nil && v.quick() })
	}
	if at < 0 || at >= len(l.queue) {
		return ""
	}
	id := l.queue[at]
	l.queue = slices.Delete(l.queue, at, at+1)
	delete(l.now, id)
	return id
}

// quick says whether it's only put in another wrapping.
func (v *Video) quick() bool { return v.Plan != nil && v.Plan.Mode != "full" }

// first puts a waiting video at the front, and has it done also by day.
func (s *Server) first(id string) (Video, error) {
	l := s.lib
	return l.Change(id, func(v *Video) error {
		i := slices.Index(l.queue, id)
		if i < 0 {
			return errors.New("it isn't waiting to be converted")
		}
		l.queue = slices.Insert(slices.Delete(l.queue, i, i+1), 0, id)
		l.now[id] = true
		l.tellQueue()
		select {
		case l.wake <- struct{}{}:
		default:
		}
		return nil
	})
}

// line stops or starts many at once: the ones this person may change, in the hidden section or outside it.
func (s *Server) line(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct {
		Do     string // stop, again, or stop-copies
		Hidden bool
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	if in.Hidden && !p.Open {
		return errLocked
	}
	l, n := s.lib, 0
	l.mu.Lock()
	defer l.mu.Unlock()
	var list []*Video
	for _, v := range l.videos {
		if v.Hidden == in.Hidden && v.Deleted == nil && v.seenBy(p) && v.manages(p) {
			list = append(list, v)
		}
	}
	slices.SortFunc(list, func(a, b *Video) int { return a.Added.Compare(b.Added) })
	switch in.Do {
	case "stop": // the waiting ones first, or the next would begin
		for _, v := range list {
			if v.Status == Queued {
				l.unline(v)
				l.changed(v)
				n++
			}
		}
		for _, v := range list {
			if stop := l.stopping[v.ID]; stop != nil {
				stop() // the conversion itself says it was stopped
				n++
			}
		}
		l.tellQueue()
	case "again":
		for _, v := range list {
			if v.Status == Failed && v.Error == wasStopped && (v.HasSource || len(v.Clips) > 0) {
				if v.Plan == nil && len(v.Clips) == 0 {
					v.Status, v.Error = Checking, ""
					go l.check(v.ID)
				} else {
					l.enqueue(v)
				}
				l.changed(v)
				n++
			}
		}
	case "stop-copies":
		for _, v := range list {
			if v.Streams != nil && (v.Streams.Status == Queued || v.Streams.Status == Making) {
				l.dropStreams(v)
				v.One, v.Streams = true, &Streams{Status: None}
				l.changed(v)
				n++
			}
		}
	default:
		return errors.New("say what to do")
	}
	reply(w, http.StatusOK, map[string]int{"n": n})
	return nil
}

// unline takes a waiting video out of the line (called with the lock held).
func (l *Library) unline(v *Video) {
	l.queue = slices.DeleteFunc(l.queue, func(x string) bool { return x == v.ID })
	delete(l.now, v.ID)
	v.Status, v.Error = Failed, wasStopped
	if v.Result != nil {
		v.Status, v.Error, v.Trim = Ready, "", v.Trimmed
	}
}

func (s *Server) setNight(w http.ResponseWriter, r *http.Request, p Person) error {
	if !p.Admin {
		return problem{http.StatusForbidden, "only admins can choose this for the site"}
	}
	var in struct{ Night *Night }
	if err := read(w, r, &in); err != nil {
		return err
	}
	if n := in.Night; n != nil && (n.From < 0 || n.From > 23 || n.To < 0 || n.To > 23 || n.From == n.To) {
		return errors.New("choose two different hours")
	}
	l := s.lib
	l.setMu.Lock()
	before := l.settings.Night
	l.settings.Night = in.Night
	err := l.saveSettings()
	if err != nil {
		l.settings.Night = before
	}
	l.setMu.Unlock()
	if err != nil {
		return err
	}
	for _, c := range []chan struct{}{l.wake, l.streamWake, l.extraWake} {
		select {
		case c <- struct{}{}:
		default:
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
