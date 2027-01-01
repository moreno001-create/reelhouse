package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Trouble is a video that didn't play for someone: what their player tried, for an admin to look at. The last ones are
// kept, in trouble.json.
type Trouble struct {
	When    time.Time `json:"when"`
	Who     string    `json:"who"`
	Video   string    `json:"video"`
	Title   string    `json:"title,omitempty"` // only in what's sent, to who may see it
	What    string    `json:"what"`
	Steps   []string  `json:"steps"`
	Browser string    `json:"browser"`
}

type troubles struct {
	mu   sync.Mutex
	list []Trouble // the last one first
}

const maxTroubles = 50

func (l *Library) openTroubles() {
	b, err := os.ReadFile(filepath.Join(l.dir, "trouble.json"))
	if err == nil {
		err = json.Unmarshal(b, &l.troubles.list)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("trouble.json can't be read: %v", err)
	}
}

func (s *Server) tellTrouble(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct {
		Video, What string
		Steps       []string
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	v, ok := s.lib.Get(in.Video)
	if !ok || !v.seenBy(p) {
		return errNotFound
	}
	line := func(t string, n int) string {
		return clip(strings.Map(func(c rune) rune {
			if c < ' ' {
				return ' '
			}
			return c
		}, t), n)
	}
	x := Trouble{When: time.Now(), Who: p.Shown, Video: v.ID, What: line(in.What, 300), Steps: []string{}, Browser: line(r.UserAgent(), 300)}
	for _, t := range in.Steps[max(0, len(in.Steps)-60):] {
		x.Steps = append(x.Steps, line(t, 200))
	}
	t := &s.lib.troubles
	t.mu.Lock()
	defer t.mu.Unlock()
	t.list = append([]Trouble{x}, t.list[:min(len(t.list), maxTroubles-1)]...)
	log.Printf("%s didn't play for %s: %s", v.ID, p.Name, x.What)
	if err := writeJSONFile(filepath.Join(s.lib.dir, "trouble.json"), t.list); err != nil {
		log.Printf("Saving what didn't play: %v", err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) listTroubles(w http.ResponseWriter, _ *http.Request, p Person) error {
	if !p.Admin {
		return problem{http.StatusForbidden, "only admins can see this"}
	}
	t := &s.lib.troubles
	t.mu.Lock()
	list := slices.Clone(t.list)
	t.mu.Unlock()
	out := []Trouble{}
	for _, x := range list {
		v, ok := s.lib.Get(x.Video)
		if ok && !v.seenBy(p) {
			continue // in the hidden section, and that's locked
		}
		if ok {
			x.Title = v.Title
		}
		out = append(out, x)
	}
	reply(w, http.StatusOK, out)
	return nil
}
