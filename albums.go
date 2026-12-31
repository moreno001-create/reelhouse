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

// Album is videos in an order of their own. Who sees it follows from who sees the videos in it: someone who can't watch
// any of them doesn't see the album either.
type Album struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Owner       string    `json:"owner"`
	OwnerName   string    `json:"ownerName"`
	Made        time.Time `json:"made"`
	Open        bool      `json:"open"` // everyone with an account may add videos
	Videos      []string  `json:"videos"`
	Share       *Share    `json:"share,omitempty"`
}

func (a *Album) manages(p Person) bool { return !p.Guest && (a.Owner == p.Name || p.Admin) }

func (l *Library) openAlbums() error {
	b, err := os.ReadFile(filepath.Join(l.dir, "albums.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(b, &l.albums)
	}
	return err
}

// albumFor is what someone gets to know about an album, nil for nothing (called with the lock held).
func (l *Library) albumFor(a *Album, p Person) *Album {
	c := *a
	c.Videos = []string{}
	for _, id := range a.Videos {
		if v := l.videos[id]; v != nil && v.Deleted == nil && !v.Hidden && v.seenBy(p) {
			c.Videos = append(c.Videos, id)
		}
	}
	if len(c.Videos) == 0 && !a.manages(p) && (p.Guest || p.Kid || !a.Open) {
		return nil
	}
	if p.Guest {
		c.Owner, c.OwnerName, c.Open = "", "", false
	}
	c.Share = a.Share.viewFor(a.manages(p))
	return &c
}

func (l *Library) albumsFor(p Person) []*Album {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []*Album{}
	for _, a := range l.albums {
		if c := l.albumFor(a, p); c != nil {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b *Album) int { return b.Made.Compare(a.Made) })
	return out
}

// tellAlbum tells the open pages about an album (called with the lock held).
func (l *Library) tellAlbum(a *Album) {
	l.events.SendEach("album", func(p Person) any {
		if c := l.albumFor(a, p); c != nil {
			return c
		}
		return nil
	}, map[string]string{"album": a.ID})
}

func (l *Library) tellAlbumsOf(id string) {
	for _, a := range l.albums {
		if slices.Contains(a.Videos, id) {
			l.tellAlbum(a)
		}
	}
}

// saveAlbums is called with the lock held.
func (l *Library) saveAlbums() {
	if err := writeJSONFile(filepath.Join(l.dir, "albums.json"), l.albums); err != nil {
		log.Printf("Saving the albums: %v", err)
	}
}

// addTo puts videos at the end of an album, each once (called with the lock held).
func (l *Library) addTo(a *Album, ids ...string) {
	for _, id := range ids {
		if l.videos[id] != nil && !slices.Contains(a.Videos, id) {
			a.Videos = append(slices.Clone(a.Videos), id)
		}
	}
}

func (l *Library) newAlbum(title string, p Person) *Album {
	a := &Album{ID: newID(), Title: title, Owner: p.Name, OwnerName: p.Shown, Made: time.Now(), Videos: []string{}}
	l.albums[a.ID] = a
	return a
}

var errNoAlbum = problem{http.StatusNotFound, "that album isn't here any more"}

// changeAlbum lets f change an album p may see; f says no with an error.
func (s *Server) changeAlbum(w http.ResponseWriter, id string, p Person, f func(a *Album) error) error {
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.albums[id]
	if a == nil || l.albumFor(a, p) == nil {
		return errNoAlbum
	}
	if err := f(a); err != nil {
		return err
	}
	l.saveAlbums()
	l.tellAlbum(a)
	reply(w, http.StatusOK, l.albumFor(a, p))
	return nil
}

func mayChange(a *Album, p Person) error {
	if !a.manages(p) {
		return problem{http.StatusForbidden, "only " + a.OwnerName + " or an admin can change this album"}
	}
	return nil
}

type albumEdit struct {
	Title, Description *string
	Open               *bool
	Videos             []string
}

func (in albumEdit) apply(a *Album) error {
	if in.Title != nil {
		if a.Title = strings.TrimSpace(clip(*in.Title, 200)); a.Title == "" {
			return errors.New("give the album a name")
		}
	}
	if in.Description != nil {
		a.Description = strings.TrimSpace(clip(*in.Description, 5000))
	}
	if in.Open != nil {
		a.Open = *in.Open
	}
	return nil
}

func (s *Server) makeAlbum(w http.ResponseWriter, r *http.Request, p Person) error {
	var in albumEdit
	if err := read(w, r, &in); err != nil {
		return err
	}
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.newAlbum("", p)
	if in.Title == nil {
		in.Title = new(string)
	}
	if err := in.apply(a); err != nil {
		delete(l.albums, a.ID)
		return err
	}
	l.addTo(a, l.seen(in.Videos, p)...)
	l.saveAlbums()
	l.tellAlbum(a)
	reply(w, http.StatusCreated, l.albumFor(a, p))
	return nil
}

// seen keeps the videos someone may watch (called with the lock held).
func (l *Library) seen(ids []string, p Person) []string {
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { v := l.videos[id]; return v == nil || v.Hidden || !v.seenBy(p) })
}

func (s *Server) editAlbum(w http.ResponseWriter, r *http.Request, p Person) error {
	var in albumEdit
	if err := read(w, r, &in); err != nil {
		return err
	}
	return s.changeAlbum(w, r.PathValue("id"), p, func(a *Album) error {
		if err := mayChange(a, p); err != nil {
			return err
		}
		c := *a
		if err := in.apply(&c); err != nil {
			return err
		}
		if in.Videos != nil { // a new order; what isn't in it (they may not see it) goes to the end
			var order []string
			for _, id := range slices.Concat(in.Videos, a.Videos) {
				if slices.Contains(a.Videos, id) && !slices.Contains(order, id) {
					order = append(order, id)
				}
			}
			c.Videos = order
		}
		*a = c
		return nil
	})
}

func (s *Server) removeAlbum(w http.ResponseWriter, r *http.Request, p Person) error {
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.albums[r.PathValue("id")]
	if a == nil || l.albumFor(a, p) == nil {
		return errNoAlbum
	}
	if err := mayChange(a, p); err != nil {
		return err
	}
	delete(l.albums, a.ID)
	l.saveAlbums()
	l.events.Send("gone", map[string]string{"album": a.ID})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) addToAlbum(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct{ Videos []string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	return s.changeAlbum(w, r.PathValue("id"), p, func(a *Album) error {
		if !a.Open {
			if err := mayChange(a, p); err != nil {
				return err
			}
		}
		s.lib.addTo(a, s.lib.seen(in.Videos, p)...)
		return nil
	})
}

func (s *Server) takeFromAlbum(w http.ResponseWriter, r *http.Request, p Person) error {
	id := r.PathValue("video")
	return s.changeAlbum(w, r.PathValue("id"), p, func(a *Album) error {
		if v := s.lib.videos[id]; v == nil || !v.manages(p) { // people may take their own videos out of any album
			if err := mayChange(a, p); err != nil {
				return err
			}
		}
		a.Videos = slices.DeleteFunc(slices.Clone(a.Videos), func(x string) bool { return x == id })
		return nil
	})
}

func (s *Server) shareAlbum(w http.ResponseWriter, r *http.Request, p Person) error {
	in, err := readShare(w, r)
	if err != nil {
		return err
	}
	return s.changeAlbum(w, r.PathValue("id"), p, func(a *Album) error {
		if err := mayChange(a, p); err != nil {
			return err
		}
		a.Share = in.apply(a.Share, p)
		return nil
	})
}

func (s *Server) unshareAlbum(w http.ResponseWriter, r *http.Request, p Person) error {
	return s.changeAlbum(w, r.PathValue("id"), p, func(a *Album) error {
		if err := mayChange(a, p); err != nil {
			return err
		}
		a.Share = nil
		return nil
	})
}
