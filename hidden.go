package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The hidden section has a password of its own. Until someone who may open it gives that, its videos aren't there for
// anyone: not for their owner or an admin either, in no list, search, news, storage page, album or link. seenBy decides
// it, so knowing a video's address doesn't help. The files on the drive aren't encrypted.

// Settings are what admins choose for the whole site.
type Settings struct {
	Kids   []string    `json:"kids,omitempty"` // they only see the videos marked for kids, and their own
	Hidden *HiddenLock `json:"hidden,omitempty"`
	One    bool        `json:"one,omitempty"` // new videos get no smaller copies, unless whoever adds them says so
}

type HiddenLock struct {
	Hash   string   `json:"hash"`
	People []string `json:"people"` // who may try the password; nobody else is told there's a hidden section
}

// hiddenPass is one browser that has it open. They're only in memory: a restart locks it.
type hiddenPass struct {
	name string
	last time.Time
}

const hiddenCookie = "reel_hidden"

var hiddenIdle = 30 * time.Minute // it locks itself after this long without being used

func (l *Library) openSettings() error {
	b, err := os.ReadFile(filepath.Join(l.dir, "settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(b, &l.settings)
	}
	return err
}

// saveSettings is called with setMu held.
func (l *Library) saveSettings() error {
	return writeJSONFile(filepath.Join(l.dir, "settings.json"), l.settings)
}

func (l *Library) isKid(name string) bool {
	l.setMu.Lock()
	defer l.setMu.Unlock()
	return slices.Contains(l.settings.Kids, name)
}

// mayHide says whether someone may open the hidden section, or for an admin set it up when there's none yet.
func (l *Library) mayHide(p Person) (may, set bool) {
	l.setMu.Lock()
	defer l.setMu.Unlock()
	h := l.settings.Hidden
	if p.Guest || p.Kid {
		return false, false
	}
	if h == nil {
		return p.Admin, false
	}
	return slices.Contains(h.People, p.Name), true
}

// passWorks says whether a browser has the hidden section open; used counts as using it, so it stays open.
func (l *Library) passWorks(token, name string, used bool) bool {
	if token == "" {
		return false
	}
	l.setMu.Lock()
	defer l.setMu.Unlock()
	x := l.passes[token]
	if x == nil || x.name != name || time.Since(x.last) > hiddenIdle || l.settings.Hidden == nil || !slices.Contains(l.settings.Hidden.People, name) {
		return false
	}
	if used {
		x.last = time.Now()
	}
	return true
}

func (l *Library) newPass(name string) string {
	token := strings.ToLower(rand.Text())
	l.setMu.Lock()
	l.passes[token] = &hiddenPass{name, time.Now()}
	l.setMu.Unlock()
	l.lockLater(token, hiddenIdle)
	return token
}

// lockLater locks it once it hasn't been used for a while, also on a page that's only left open.
func (l *Library) lockLater(token string, in time.Duration) {
	time.AfterFunc(in+10*time.Millisecond, func() {
		l.setMu.Lock()
		x := l.passes[token]
		var rest time.Duration
		if x != nil {
			rest = hiddenIdle - time.Since(x.last)
		}
		l.setMu.Unlock()
		if x == nil {
			return
		}
		if rest > 0 {
			l.lockLater(token, rest)
			return
		}
		l.dropPasses(func(t string, _ *hiddenPass) bool { return t == token })
	})
}

// dropPasses locks it for some browsers. Their pages are cut off, so they load again without what's hidden.
func (l *Library) dropPasses(which func(token string, x *hiddenPass) bool) {
	var gone []string
	l.setMu.Lock()
	for t, x := range l.passes {
		if which(t, x) {
			gone = append(gone, t)
			delete(l.passes, t)
		}
	}
	l.setMu.Unlock()
	if len(gone) > 0 {
		l.events.Cut(func(p Person) bool { return slices.Contains(gone, p.pass) })
	}
}

// try checks a password against its hash: after five wrong ones it takes none for a minute. key is what it opens.
func (l *Library) try(key, hash, password string) error {
	l.mu.Lock()
	g := l.guesses[key]
	if time.Now().After(g.until) {
		if g.n >= 5 {
			g.n = 0
		}
	} else if g.n >= 5 {
		l.mu.Unlock()
		return problem{http.StatusTooManyRequests, "too many wrong passwords: try again in a minute"}
	}
	g.n++ // counted before it's checked, so many at once don't get around it
	g.until = time.Now().Add(time.Minute)
	l.guesses[key] = g
	l.mu.Unlock()
	salt, want, _ := strings.Cut(hash, ":")
	b, _ := hex.DecodeString(salt)
	if len(password) > 200 || subtle.ConstantTimeCompare([]byte(passwordHash(password, b)), []byte(want)) != 1 {
		return problem{http.StatusForbidden, "that isn't the password"}
	}
	l.mu.Lock()
	delete(l.guesses, key)
	l.mu.Unlock()
	return nil
}

// hashPassword is slow on purpose, so it's done without a lock held.
func hashPassword(password string) (string, error) {
	if len(password) < 4 || len(password) > 200 {
		return "", errors.New("the password needs at least 4 characters")
	}
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	return hex.EncodeToString(salt) + ":" + passwordHash(password, salt), nil
}

func (s *Server) hiddenCookie(w http.ResponseWriter, r *http.Request, token string) {
	c := &http.Cookie{Name: hiddenCookie, Value: token, Path: "/", HttpOnly: true, Secure: r.Header.Get("X-Forwarded-Proto") == "https", SameSite: http.SameSiteStrictMode}
	if token == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

func (s *Server) openHidden(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct{ Password string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	if may, set := s.lib.mayHide(p); !may || !set {
		return errNotFound
	}
	s.lib.setMu.Lock()
	hash := s.lib.settings.Hidden.Hash
	s.lib.setMu.Unlock()
	if err := s.lib.try("hidden "+p.Name, hash, in.Password); err != nil {
		return err
	}
	s.hiddenCookie(w, r, s.lib.newPass(p.Name))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) lockHidden(w http.ResponseWriter, r *http.Request, p Person) error {
	if p.pass != "" {
		s.lib.dropPasses(func(t string, _ *hiddenPass) bool { return hmac.Equal([]byte(t), []byte(p.pass)) })
	}
	s.hiddenCookie(w, r, "")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// setHidden sets it up (admins, when there's none yet), or changes its password or who may open it (once it's open; a new
// password needs the old one too).
func (s *Server) setHidden(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct {
		Password, Old string
		People        *[]string
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	l := s.lib
	may, set := l.mayHide(p)
	if !may || set && !p.Open {
		return errNotFound
	}
	hash := ""
	if in.Password != "" || !set {
		if set {
			l.setMu.Lock()
			old := l.settings.Hidden.Hash
			l.setMu.Unlock()
			if err := l.try("hidden "+p.Name, old, in.Old); err != nil {
				return err
			}
		}
		var err error
		if hash, err = hashPassword(in.Password); err != nil {
			return err
		}
	}
	people := []string{p.Name}
	if in.People != nil {
		l.mu.Lock()
		people = l.known(append(people, *in.People...))
		l.mu.Unlock()
		people = slices.DeleteFunc(people, func(n string) bool { return n != p.Name && l.isKid(n) })
		if !slices.Contains(people, p.Name) {
			people = append(people, p.Name)
		}
	}
	l.setMu.Lock()
	if (l.settings.Hidden != nil) != set { // someone else was quicker
		l.setMu.Unlock()
		return errors.New("that was just changed: try again")
	}
	h := &HiddenLock{Hash: hash, People: people}
	if set {
		h.Hash = l.settings.Hidden.Hash
		if hash != "" {
			h.Hash = hash
		}
		if in.People == nil {
			h.People = l.settings.Hidden.People
		}
	}
	before := l.settings.Hidden
	l.settings.Hidden = h
	err := l.saveSettings()
	if err != nil {
		l.settings.Hidden = before
	}
	l.setMu.Unlock()
	if err != nil {
		return err
	}
	l.dropPasses(func(t string, x *hiddenPass) bool {
		return t != p.pass && (hash != "" || !slices.Contains(h.People, x.name))
	})
	if !set {
		s.hiddenCookie(w, r, l.newPass(p.Name))
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// hiddenFor is what a page gets to know about the hidden section, nil for nothing.
func (l *Library) hiddenFor(p Person) any {
	may, set := l.mayHide(p)
	if !may {
		return nil
	}
	out := map[string]any{"set": set, "open": p.Open}
	if p.Open {
		l.setMu.Lock()
		out["people"] = slices.Clone(l.settings.Hidden.People)
		l.setMu.Unlock()
	}
	return out
}

// hide puts a video in the hidden section: what leads to it from outside is taken away (called with the lock held).
func (l *Library) hide(v *Video) {
	v.Hidden, v.Kids, v.Share = true, false, nil
	for _, a := range l.albums {
		if slices.Contains(a.Videos, v.ID) {
			a.Videos = slices.DeleteFunc(slices.Clone(a.Videos), func(x string) bool { return x == v.ID })
			l.saveAlbums()
			l.tellAlbum(a)
		}
	}
	for _, m := range l.people {
		m.News = slices.DeleteFunc(slices.Clone(m.News), func(n News) bool {
			return strings.Contains(n.Link, v.ID) || strings.Contains(n.Text, "“"+v.Title+"”")
		})
	}
	l.savePeople()
	for t, x := range l.tv {
		if x.video == v.ID {
			delete(l.tv, t)
		}
	}
	for _, r := range l.rooms {
		if r.Video == v.ID {
			l.endRoom(r)
		}
	}
}

// name is what the log calls a video: not by its title when that's hidden.
func (v *Video) name() string {
	if v.Hidden {
		return "a hidden video"
	}
	return v.Title
}

// cached is how long a browser may keep a video's files: nothing hidden stays behind.
func (v *Video) cached(as string) string {
	if v.Hidden {
		return "no-store"
	}
	return as
}

var errLocked = problem{http.StatusForbidden, "open the hidden section first"}

// ---- kids

func (s *Server) setKids(w http.ResponseWriter, r *http.Request, p Person) error {
	if !p.Admin {
		return problem{http.StatusForbidden, "only admins can choose who the kids are"}
	}
	var in struct{ Kids []string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	if slices.Contains(in.Kids, p.Name) {
		return errors.New("you can't make yourself one of the kids")
	}
	l := s.lib
	l.mu.Lock()
	kids := l.known(in.Kids)
	l.setMu.Lock()
	before := l.settings.Kids
	l.settings.Kids = kids
	err := l.saveSettings()
	if err != nil {
		l.settings.Kids = before
	}
	l.setMu.Unlock()
	if err == nil {
		for _, name := range kids {
			if !slices.Contains(before, name) {
				l.people[name].News = nil // it may be about videos that aren't for them
			}
		}
		l.savePeople()
	}
	l.mu.Unlock()
	if err != nil {
		return err
	}
	l.dropPasses(func(_ string, x *hiddenPass) bool { return slices.Contains(kids, x.name) })
	l.events.Cut(func(q Person) bool { return slices.Contains(before, q.Name) != slices.Contains(kids, q.Name) })
	w.WriteHeader(http.StatusNoContent)
	return nil
}
