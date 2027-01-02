package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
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

// TVs with the Reelhouse app. A TV can't sign in with Homeport, so it shows a code that someone with an account types in
// here. From then on it has a key of its own, for what guests see of a site that's open to anyone: never hidden videos,
// nor ones for accounts or chosen people only, as anyone in the room can use it. It asks under /open/, which Homeport
// lets through to us without an account.

// TV is one that was let in.
type TV struct {
	ID      string           `json:"id"`
	Name    string           `json:"name"`
	By      string           `json:"by"`
	ByShown string           `json:"byShown"`
	Made    time.Time        `json:"made"`
	Seen    time.Time        `json:"seen"`
	Hash    string           `json:"hash,omitempty"` // of its key: kept here, never sent
	Places  map[string]Place `json:"places,omitempty"`
}

// asking is a TV that shows a code and waits.
type asking struct {
	code, name, from string
	until            time.Time
	key              string // once it's let in
}

const (
	codeLasts  = 10 * time.Minute
	mostAsking = 100
	mostFrom   = 5 // TVs asking from one address
)

func (l *Library) openTVs() error {
	b, err := os.ReadFile(filepath.Join(l.dir, "tvs.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(b, &l.tvs)
	}
	return err
}

// saveTVs is called with the lock held.
func (l *Library) saveTVs() {
	if err := writeJSONFile(filepath.Join(l.dir, "tvs.json"), l.tvs); err != nil {
		log.Printf("Saving the TVs: %v", err)
	}
}

func keyHash(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

// newCode is six letters that are easy to tell apart on a screen across the room.
func newCode() string {
	const letters = "ABCDEFGHJKMNPQRSTUVWXYZ"
	b, out := make([]byte, 64), []byte{}
	_, _ = rand.Read(b)
	for _, c := range b {
		if int(c) < 256/len(letters)*len(letters) && len(out) < 6 {
			out = append(out, letters[int(c)%len(letters)])
		}
	}
	return string(out)
}

// askTV gives a TV its code, and a secret to ask with whether it was let in.
func (s *Server) askTV(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Name string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	from := r.Header.Get("X-Forwarded-For")
	from = strings.TrimSpace(from[strings.LastIndex(from, ",")+1:])
	l, now, n := s.lib, time.Now(), 0
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, a := range l.asking {
		if now.After(a.until) {
			delete(l.asking, k)
		} else if a.from == from {
			n++
		}
	}
	if n >= mostFrom || len(l.asking) >= mostAsking {
		return problem{http.StatusTooManyRequests, "too many TVs are asking: try again in ten minutes"}
	}
	a := &asking{name: clip(strings.TrimSpace(in.Name), 60), from: from, until: now.Add(codeLasts)}
	if a.name == "" {
		a.name = "TV"
	}
	for a.code == "" || slices.ContainsFunc(mapValues(l.asking), func(o *asking) bool { return o.code == a.code }) {
		a.code = newCode()
	}
	secret := strings.ToLower(rand.Text())
	l.asking[secret] = a
	reply(w, http.StatusOK, map[string]any{"code": a.code, "secret": secret, "seconds": int(codeLasts.Seconds())})
	return nil
}

func mapValues[K comparable, V any](m map[K]V) []V {
	out := make([]V, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// waitTV tells a TV its key, once, when someone typed in its code.
func (s *Server) waitTV(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Secret string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.asking[in.Secret]
	if a == nil || time.Now().After(a.until) {
		return problem{http.StatusGone, "that code isn't valid any more"}
	}
	if a.key == "" {
		w.WriteHeader(http.StatusAccepted)
		return nil
	}
	delete(l.asking, in.Secret)
	reply(w, http.StatusOK, map[string]string{"key": a.key})
	return nil
}

// letIn is for someone with an account, with the code their TV shows.
func (s *Server) letIn(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct{ Code string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	code := strings.Map(func(c rune) rune {
		if c >= 'A' && c <= 'Z' {
			return c
		}
		return -1
	}, strings.ToUpper(in.Code))
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, a := range l.asking {
		if a.code != code || a.key != "" || time.Now().After(a.until) {
			continue
		}
		a.key = strings.ToLower(rand.Text())
		t := &TV{ID: newID(), Name: a.name, By: p.Name, ByShown: p.Shown, Made: time.Now(), Seen: time.Now(), Hash: keyHash(a.key), Places: map[string]Place{}}
		l.tvs = append(l.tvs, t)
		l.saveTVs()
		reply(w, http.StatusOK, t.shown())
		return nil
	}
	return errors.New("no TV is showing that code now: look whether it has a new one")
}

func (t *TV) shown() TV {
	c := *t
	c.Hash, c.Places = "", nil
	return c
}

func (s *Server) listTVs(w http.ResponseWriter, _ *http.Request, p Person) error {
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []TV{}
	for _, t := range l.tvs {
		if t.By == p.Name || p.Admin {
			out = append(out, t.shown())
		}
	}
	reply(w, http.StatusOK, out)
	return nil
}

func (s *Server) dropTV(w http.ResponseWriter, r *http.Request, p Person) error {
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	i := slices.IndexFunc(l.tvs, func(t *TV) bool { return t.ID == r.PathValue("id") && (t.By == p.Name || p.Admin) })
	if i < 0 {
		return errNotFound
	}
	l.tvs = slices.Delete(l.tvs, i, i+1)
	l.saveTVs()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// tvOf finds the one that asks by its key.
func (l *Library) tvOf(r *http.Request) (string, bool) {
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !tokenRe.MatchString(key) {
		return "", false
	}
	hash := keyHash(key)
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, t := range l.tvs {
		if t.Hash == hash {
			if time.Since(t.Seen) > time.Hour {
				t.Seen = time.Now()
				l.saveTVs()
			}
			return t.ID, true
		}
	}
	return "", false
}

func (s *Server) tvAll(w http.ResponseWriter, _ *http.Request, p Person) error {
	videos := []*Video{}
	for _, v := range s.lib.List() {
		if x := v.viewFor(p); x != nil {
			videos = append(videos, x)
		}
	}
	albums := s.lib.albumsFor(p)
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.tvBy(p)
	if t == nil {
		return errNotFound
	}
	places := map[string]Place{}
	for id, x := range t.Places {
		if v := l.videos[id]; v != nil && v.seenBy(p) {
			places[id] = x
		}
	}
	reply(w, http.StatusOK, map[string]any{"name": t.Name, "videos": videos, "albums": albums, "places": places})
	return nil
}

// tvBy is the TV itself (called with the lock held). As a person it has no account, and its id for a name.
func (l *Library) tvBy(p Person) *TV {
	i := slices.IndexFunc(l.tvs, func(t *TV) bool { return p.Name == "tv "+t.ID })
	if i < 0 {
		return nil
	}
	return l.tvs[i]
}

// tvPlace keeps how far a TV is, apart from everybody's own places.
func (s *Server) tvPlace(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct {
		At, Watched float64
		Forget      bool
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	v, t := l.videos[r.PathValue("id")], l.tvBy(p)
	if t == nil || v == nil || v.Result == nil || !v.seenBy(p) {
		return errNotFound
	}
	if t.Places == nil {
		t.Places = map[string]Place{}
	}
	if in.Forget {
		delete(t.Places, v.ID)
	} else {
		var before *Place
		if b, ok := t.Places[v.ID]; ok {
			before = &b
		}
		x := placeIn(v, in.At)
		l.count(p, v, before, x.At, in.Watched, x.Done)
		t.Places[v.ID] = x
	}
	l.saveTVs()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// forTVs are the addresses the app uses.
func (s *Server) forTVs(mux *http.ServeMux) {
	failed := func(w http.ResponseWriter, err error) {
		code := http.StatusBadRequest
		var pr problem
		if errors.As(err, &pr) {
			code = pr.code
		} else if errors.Is(err, errNotFound) {
			code = http.StatusNotFound
		}
		reply(w, code, map[string]string{"error": sentence(err)})
	}
	plain := func(pattern string, h func(http.ResponseWriter, *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if err := h(w, r); err != nil {
				failed(w, err)
			}
		})
	}
	on := func(pattern string, h handler) {
		plain(pattern, func(w http.ResponseWriter, r *http.Request) error {
			id, ok := s.lib.tvOf(r)
			if !ok {
				return problem{http.StatusUnauthorized, "this TV isn't connected any more"}
			}
			return h(w, r, Person{Name: "tv " + id, Guest: true, Public: true})
		})
	}
	plain("POST /open/tv/ask", s.askTV)
	plain("POST /open/tv/wait", s.waitTV)
	on("GET /open/tv/all", s.tvAll)
	on("POST /open/tv/media/{id}/place", s.tvPlace)
	on("GET /open/tv/media/{id}/hls/{version}/{file}", s.stream)
	on("GET /open/tv/media/{id}/video.mp4", s.video)
	on("GET /open/tv/media/{id}/original.mp4", s.originalFile)
	on("GET /open/tv/media/{id}/picture.jpg", s.pictureFile)
	on("GET /open/tv/media/{id}/subtitles.vtt", s.watchFile("subtitles.vtt", "text/vtt; charset=utf-8"))
	on("GET /open/tv/media/{id}/words/{lang}", func(w http.ResponseWriter, r *http.Request, p Person) error {
		v, err := s.watchable(r, p)
		if err != nil {
			return err
		}
		return s.words(w, r, v, v.cached("private, max-age=86400"))
	})
}
