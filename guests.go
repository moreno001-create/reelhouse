package main

import (
	"cmp"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Who sees what. People with an account see every video, except the ones for chosen people. Guests (nobody Homeport
// knows) see only what Homeport lets them reach: when Reelhouse is open to anyone, the videos that aren't for accounts
// or chosen people only; and always the video or album of a share link, under /s/ and the link's secret.

// Share is a link that opens one video, or an album, without an account.
type Share struct {
	Token string     `json:"token"`
	Made  time.Time  `json:"made"`
	By    string     `json:"by"`
	Admin bool       `json:"admin,omitempty"` // By was an admin
	Ends  *time.Time `json:"ends,omitempty"`
	Hash  string     `json:"hash,omitempty"` // of its password: kept here, never sent
	Plays int        `json:"plays"`

	Locked bool `json:"locked,omitempty"` // it has a password (only in what's sent)
}

// viewFor is the link as its makers see it; nobody else is told, as whoever has it can hand it on.
func (sh *Share) viewFor(manages bool) *Share {
	if sh == nil || !manages {
		return nil
	}
	c := *sh
	c.Hash, c.Locked = "", sh.Hash != ""
	return &c
}

func (sh *Share) works() bool { return sh != nil && (sh.Ends == nil || time.Now().Before(*sh.Ends)) }

func (v *Video) manages(p Person) bool { return !p.Guest && (v.Owner == p.Name || p.Admin) }

// seenBy says whether someone may watch it at all.
func (v *Video) seenBy(p Person) bool {
	if v.Hidden && !p.Open {
		return false
	}
	if p.Guest {
		return p.Public && !v.Private && len(v.Only) == 0 && v.Deleted == nil && v.Result != nil
	}
	return len(v.Only) == 0 || v.manages(p) || slices.Contains(v.Only, p.Name)
}

// viewFor is what someone gets to know about a video, nil for nothing.
func (v Video) viewFor(p Person) *Video {
	if !v.seenBy(p) {
		return nil
	}
	if p.Guest {
		return v.outside()
	}
	v.Share = v.Share.viewFor(v.manages(p))
	if !v.manages(p) {
		v.Clips = nil // they may not see the videos these are from
	}
	return &v
}

// outside is what people without an account get to know: nothing about who, when it was filmed or what the file was
// called.
func (v Video) outside() *Video {
	out := &Video{ID: v.ID, Title: v.Title, Description: v.Description, Added: v.Added, Status: Ready, Picture: v.Picture,
		Source: v.Source, Result: v.Result, Plan: v.Plan, Took: v.Took, Preview: v.Preview, Chapters: v.Chapters, Intro: v.Intro, Original: v.Original}
	if v.Streams != nil && v.Streams.Status == Ready {
		out.Streams = v.Streams
	}
	if v.Subs != nil && v.Subs.Status == Ready {
		out.Subs = v.Subs
	}
	return out
}

// watchable finds a video that p may watch.
func (s *Server) watchable(r *http.Request, p Person) (Video, error) {
	v, ok := s.lib.Get(r.PathValue("id"))
	if !ok || !v.seenBy(p) {
		return Video{}, errNotFound
	}
	return v, nil
}

// ---- making links

type shareEdit struct {
	Ends     *time.Time // when it stops, nil for never
	Password *string    // nil leaves it, "" takes it off
	hash     string
}

func readShare(w http.ResponseWriter, r *http.Request) (shareEdit, error) {
	var in shareEdit
	if r.ContentLength == 0 {
		return in, nil
	}
	if err := read(w, r, &in); err != nil {
		return in, err
	}
	if in.Ends != nil && in.Ends.Before(time.Now()) {
		return in, errors.New("choose an end in the future")
	}
	if in.Password != nil && *in.Password != "" {
		hash, err := hashPassword(*in.Password)
		if err != nil {
			return in, err
		}
		in.hash = hash
	}
	return in, nil
}

func passwordHash(password string, salt []byte) string {
	k, err := pbkdf2.Key(sha256.New, password, salt, 300_000, 32)
	if err != nil {
		panic(err)
	}
	return hex.EncodeToString(k)
}

// apply makes a link, or changes the one there is: it stays the same link until it's turned off.
func (in shareEdit) apply(old *Share, p Person) *Share {
	sh := &Share{Token: strings.ToLower(rand.Text()), Made: time.Now(), By: p.Name, Admin: p.Admin}
	if old != nil {
		*sh = *old
	}
	sh.Ends = in.Ends
	if in.Password != nil {
		sh.Hash = in.hash
	}
	return sh
}

func (s *Server) share(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.mine(r, p)
	if err != nil {
		return err
	}
	in, err := readShare(w, r)
	if err != nil {
		return err
	}
	return s.change(w, p, v.ID, func(v *Video) error {
		if v.Deleted != nil {
			return errors.New("take it out of the trash first")
		}
		if v.Hidden {
			return errors.New("a hidden video can't be shared")
		}
		v.Share = in.apply(v.Share, p)
		return nil
	})
}

func (s *Server) unshare(id string) (Video, error) {
	return s.lib.Change(id, func(v *Video) error { v.Share = nil; return nil })
}

// ---- opening links

var tokenRe = regexp.MustCompile(`^[a-z0-9]{26}$`)

// shared is what a link opens.
type shared struct {
	Share
	Title, Description string
	Album              bool
	Videos             []Video
}

// Shared finds what a link opens. An album's link opens the videos its maker may share: their own, and for an admin also
// other people's, unless those are for accounts or chosen people only.
func (l *Library) Shared(token string) (shared, bool) {
	if !tokenRe.MatchString(token) {
		return shared{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, v := range l.videos {
		if v.Share != nil && v.Share.Token == token {
			return shared{Share: *v.Share, Title: v.Title, Description: v.Description, Videos: []Video{l.view(v)}}, v.Share.works() && v.Deleted == nil && !v.Hidden
		}
	}
	for _, a := range l.albums {
		if a.Share == nil || a.Share.Token != token {
			continue
		}
		out := shared{Share: *a.Share, Title: a.Title, Description: a.Description, Album: true}
		for _, id := range a.Videos {
			v := l.videos[id]
			if v != nil && v.Deleted == nil && v.Result != nil && !v.Hidden && (v.Owner == a.Share.By || a.Share.Admin && !v.Private && len(v.Only) == 0) {
				out.Videos = append(out.Videos, l.view(v))
			}
		}
		return out, a.Share.works()
	}
	return shared{}, false
}

// openSecret is what the cookies of opened links are signed with.
func (l *Library) openSecret() error {
	path := filepath.Join(l.dir, "secret")
	b, err := os.ReadFile(path)
	if err == nil && len(b) == 32 {
		l.secret = b
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l.secret = make([]byte, 32)
	_, _ = rand.Read(l.secret)
	return os.WriteFile(path, l.secret, 0o600)
}

// proof is the cookie of someone who gave a link's password. It stops counting when the password changes.
func (l *Library) proof(sh Share) string {
	m := hmac.New(sha256.New, l.secret)
	m.Write([]byte(sh.Token + " " + sh.Hash))
	return hex.EncodeToString(m.Sum(nil))
}

func shareCookie(token string) string { return "reel_" + token[:10] }

func (s *Server) unlocked(r *http.Request, sh Share) bool {
	if sh.Hash == "" {
		return true
	}
	c, err := r.Cookie(shareCookie(sh.Token))
	return err == nil && hmac.Equal([]byte(c.Value), []byte(s.lib.proof(sh)))
}

type guesses struct {
	n     int
	until time.Time
}

// unlock checks a link's password.
func (s *Server) unlock(w http.ResponseWriter, r *http.Request, x shared) error {
	var in struct{ Password string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	l := s.lib
	if x.Hash != "" {
		if err := l.try(x.Token, x.Hash, in.Password); err != nil {
			return err
		}
	}
	http.SetCookie(w, &http.Cookie{Name: shareCookie(x.Token), Value: l.proof(x.Share), Path: "/s/" + x.Token, MaxAge: 30 * 24 * 3600, HttpOnly: true,
		Secure: r.Header.Get("X-Forwarded-Proto") == "https", SameSite: http.SameSiteLaxMode})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// played counts a play through a link: once for the link, and for each of its videos.
func (s *Server) played(w http.ResponseWriter, r *http.Request, x shared) error {
	var in struct {
		Video string
		Again bool // the link's play was counted with another video
	}
	if r.ContentLength != 0 {
		if err := read(w, r, &in); err != nil {
			return err
		}
	}
	l := s.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	if slices.ContainsFunc(x.Videos, func(v Video) bool { return v.ID == in.Video }) && l.videos[in.Video] != nil {
		l.countLink(in.Video)
	}
	if in.Again {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	more := func(sh *Share) *Share { c := *sh; c.Plays++; return &c }
	for _, v := range l.videos {
		if v.Share != nil && v.Share.Token == x.Token {
			v.Share = more(v.Share)
			l.changed(v)
		}
	}
	for _, a := range l.albums {
		if a.Share != nil && a.Share.Token == x.Token {
			a.Share = more(a.Share)
			l.saveAlbums()
			l.tellAlbum(a)
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) sharing(mux *http.ServeMux) {
	// The page comes for any link, and says itself when it doesn't work.
	mux.HandleFunc("GET /s/{token}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		s.asset(w, r, "web/share.html")
	})
	// What the page needs, where people without an account can get it.
	mux.HandleFunc("GET /open/{file...}", func(w http.ResponseWriter, r *http.Request) { s.asset(w, r, "web/"+r.PathValue("file")) })

	// What's under a link needs no account: the link is the key, with its password when it has one.
	link := func(pattern string, needsPassword bool, f func(w http.ResponseWriter, r *http.Request, x shared) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Robots-Tag", "noindex, nofollow")
			w.Header().Set("Cache-Control", "private, no-cache") // asked again each time, so it stops when the link does
			x, ok := s.lib.Shared(r.PathValue("token"))
			var err error
			switch {
			case !ok:
				err = problem{http.StatusNotFound, "this link doesn't work any more"}
			case r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Reelhouse") != "1":
				err = problem{http.StatusForbidden, "missing X-Reelhouse header"}
			case needsPassword && !s.unlocked(r, x.Share):
				err = problem{http.StatusUnauthorized, "this link needs its password"}
			default:
				err = f(w, r, x)
			}
			if err != nil {
				var pr problem
				code := http.StatusNotFound
				if errors.As(err, &pr) {
					code = pr.code
				}
				reply(w, code, map[string]string{"error": sentence(err)})
			}
		})
	}
	mux.HandleFunc("GET /s/tv/{token}/video.mp4", s.tvFile("video.mp4", "video/mp4"))
	mux.HandleFunc("GET /s/tv/{token}/picture.jpg", s.tvFile("picture.jpg", "image/jpeg"))
	link("POST /s/{token}/open", false, s.unlock)
	link("POST /s/{token}/played", true, s.played)
	link("GET /s/{token}/info", true, func(w http.ResponseWriter, _ *http.Request, x shared) error {
		videos := []*Video{}
		for _, v := range x.Videos {
			videos = append(videos, v.outside())
		}
		reply(w, http.StatusOK, map[string]any{"title": x.Title, "description": x.Description, "album": x.Album, "videos": videos})
		return nil
	})
	media := func(path string, f func(w http.ResponseWriter, r *http.Request, v Video) error) {
		link("GET /s/{token}/{id}/"+path, true, func(w http.ResponseWriter, r *http.Request, x shared) error {
			i := slices.IndexFunc(x.Videos, func(v Video) bool { return v.ID == r.PathValue("id") })
			if i < 0 || x.Videos[i].Result == nil {
				return errNotFound
			}
			return f(w, r, x.Videos[i])
		})
	}
	media("original.mp4", func(w http.ResponseWriter, r *http.Request, v Video) error {
		if v.Original == nil {
			return errNotFound
		}
		return s.file(w, r, v.ID, "original.mp4", "video/mp4")
	})
	media("video.mp4", func(w http.ResponseWriter, r *http.Request, v Video) error {
		return s.file(w, r, v.ID, "video.mp4", "video/mp4")
	})
	media("picture.jpg", func(w http.ResponseWriter, r *http.Request, v Video) error {
		return s.file(w, r, v.ID, "picture.jpg", "image/jpeg")
	})
	media("preview.jpg", func(w http.ResponseWriter, r *http.Request, v Video) error {
		return s.file(w, r, v.ID, "preview.jpg", "image/jpeg")
	})
	media("subtitles.vtt", func(w http.ResponseWriter, r *http.Request, v Video) error {
		return s.file(w, r, v.ID, "subtitles.vtt", "text/vtt; charset=utf-8")
	})
	media("words/{lang}", func(w http.ResponseWriter, r *http.Request, v Video) error {
		return s.words(w, r, v, "private, no-cache")
	})
	media("hls/{version}/{file}", func(w http.ResponseWriter, r *http.Request, v Video) error {
		return s.streamFile(w, r, v, "private, no-cache")
	})
}

func (s *Server) streamFile(w http.ResponseWriter, r *http.Request, v Video, cache string) error {
	name := r.PathValue("file")
	if v.Streams == nil || v.Streams.Status != Ready || v.Streams.Version != r.PathValue("version") || !streamFileRe.MatchString(name) {
		return errNotFound
	}
	kind := "video/mp4"
	if strings.HasSuffix(name, ".m3u8") {
		kind = "application/vnd.apple.mpegurl"
	}
	w.Header().Set("Cache-Control", cmp.Or(cache, "no-store"))
	return s.file(w, r, v.ID, filepath.Join("hls", name), kind)
}
