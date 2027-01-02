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
	"time"
)

// Member is someone with an account who has opened Reelhouse, with how far they are in each video.
type Member struct {
	Name   string           `json:"name"`
	Shown  string           `json:"shown"`
	Places map[string]Place `json:"places,omitempty"`

	News    []News   `json:"news,omitempty"`  // the last first
	Quiet   []string `json:"quiet,omitempty"` // the kinds of news they don't want
	Devices []Device `json:"devices,omitempty"`

	OBS *OBS `json:"obs,omitempty"`
}

// Place is how far someone is in a video.
type Place struct {
	At   float64   `json:"at"`             // seconds
	Of   float64   `json:"of"`             // the video's length then
	Done bool      `json:"done,omitempty"` // watched to the end
	When time.Time `json:"when"`
}

func (l *Library) openPeople() error {
	b, err := os.ReadFile(filepath.Join(l.dir, "people.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(b, &l.people)
	}
	return err
}

// savePeople is called with the lock held.
func (l *Library) savePeople() {
	if err := writeJSONFile(filepath.Join(l.dir, "people.json"), l.people); err != nil {
		log.Printf("Saving who watched what: %v", err)
	}
}

// member finds or adds someone (called with the lock held).
func (l *Library) member(p Person) *Member {
	m := l.people[p.Name]
	if m == nil {
		m = &Member{Name: p.Name}
		l.people[p.Name] = m
	}
	if m.Shown != p.Shown || m.Places == nil {
		m.Shown = p.Shown
		if m.Places == nil {
			m.Places = map[string]Place{}
		}
		l.savePeople()
	}
	return m
}

// placesFor leaves out the videos they may not see now.
func (l *Library) placesFor(m *Member, p Person) map[string]Place {
	out := map[string]Place{}
	for id, x := range m.Places {
		if v := l.videos[id]; v != nil && v.seenBy(p) {
			out[id] = x
		}
	}
	return out
}

// known keeps the names of people who have opened Reelhouse, each once.
func (l *Library) known(names []string) []string {
	var out []string
	for _, n := range names {
		if l.people[n] != nil && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// everyone lists who can be chosen, for the pages (called with the lock held).
func (l *Library) everyone() []map[string]string {
	out := []map[string]string{}
	for _, m := range l.people {
		out = append(out, map[string]string{"name": m.Name, "shown": m.Shown})
	}
	slices.SortFunc(out, func(a, b map[string]string) int { return strings.Compare(a["shown"]+a["name"], b["shown"]+b["name"]) })
	return out
}

func placeIn(v *Video, at float64) Place {
	of := v.Result.Duration
	x := Place{At: min(max(0, at), of), Of: of, When: time.Now()}
	x.Done = of-x.At < max(3, min(30, of*0.04)) // the credits
	return x
}

// SetPlace keeps how far someone is, and tells their other pages. nil forgets it. watched are the seconds that played
// since the last time.
func (l *Library) SetPlace(p Person, id string, at *float64, watched float64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	v := l.videos[id]
	if v == nil || v.Result == nil || !v.seenBy(p) {
		return errNotFound
	}
	m := l.member(p)
	news := map[string]any{"id": id, "place": nil}
	if at == nil {
		delete(m.Places, id)
	} else {
		x := placeIn(v, *at)
		var before *Place
		if b, ok := m.Places[id]; ok {
			before = &b
		}
		l.count(p, v, before, x.At, watched, x.Done)
		m.Places[id] = x
		news["place"] = x
	}
	l.savePeople()
	l.events.SendEach("place", func(q Person) any {
		if q.Name == p.Name && !q.Guest {
			return news
		}
		return nil
	}, nil)
	return nil
}

func (s *Server) place(w http.ResponseWriter, r *http.Request, p Person) error {
	var at *float64
	var watched float64
	if r.Method != http.MethodDelete {
		var in struct{ At, Watched float64 }
		if err := read(w, r, &in); err != nil {
			return err
		}
		at, watched = &in.At, in.Watched
	}
	if err := s.lib.SetPlace(p, r.PathValue("id"), at, watched); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---- comments and hearts, from people with an account

type Comment struct {
	ID    string    `json:"id"`
	Who   string    `json:"who"`
	Shown string    `json:"shown"`
	Text  string    `json:"text"`
	When  time.Time `json:"when"`
}

func (s *Server) comment(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.watchable(r, p)
	if err != nil {
		return err
	}
	var in struct{ Text string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	text := strings.TrimSpace(clip(in.Text, 2000))
	if text == "" {
		return errors.New("write something first")
	}
	return s.change(w, p, v.ID, func(v *Video) error {
		if len(v.Comments) >= 1000 {
			return errors.New("this video has as many comments as fit")
		}
		v.Comments = append(slices.Clone(v.Comments), Comment{ID: newID(), Who: p.Name, Shown: p.Shown, Text: text, When: time.Now()})
		to := []string{v.Owner} // and who wrote something before
		for _, c := range v.Comments {
			to = append(to, c.Who)
		}
		s.lib.notify(v, "comment", p.Name, p.Shown+" about “"+v.Title+"”: "+clip(text, 140), "#/v/"+v.ID, to)
		return nil
	})
}

// uncomment deletes a comment: its writer may, and who may change the video.
func (s *Server) uncomment(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.watchable(r, p)
	if err != nil {
		return err
	}
	return s.change(w, p, v.ID, func(v *Video) error {
		i := slices.IndexFunc(v.Comments, func(c Comment) bool { return c.ID == r.PathValue("comment") })
		if i < 0 {
			return problem{http.StatusNotFound, "that comment isn't here any more"}
		}
		if v.Comments[i].Who != p.Name && !v.manages(p) {
			return problem{http.StatusForbidden, "only its writer can delete this comment"}
		}
		v.Comments = slices.Delete(slices.Clone(v.Comments), i, i+1)
		return nil
	})
}

func (s *Server) heart(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.watchable(r, p)
	if err != nil {
		return err
	}
	return s.change(w, p, v.ID, func(v *Video) error {
		v.Hearts = slices.DeleteFunc(slices.Clone(v.Hearts), func(n string) bool { return n == p.Name })
		if r.Method == http.MethodPost {
			v.Hearts = append(v.Hearts, p.Name)
		}
		return nil
	})
}
