package main

import (
	"crypto/rand"
	"errors"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Who sees what. People with an account see every video. Guests (nobody Homeport knows) see only what Homeport lets
// them reach: when Reelhouse is open to anyone, the videos that aren't for accounts only; and always the one video of a
// share link, under /s/ and the link's secret.

// Share is a link that opens one video without an account.
type Share struct {
	Token string    `json:"token"`
	Made  time.Time `json:"made"`
	By    string    `json:"by"`
}

func (v *Video) manages(p Person) bool { return !p.Guest && (v.Owner == p.Name || p.Admin) }

// seenBy says whether someone may watch it at all.
func (v *Video) seenBy(p Person) bool {
	return !p.Guest || p.Public && !v.Private && v.Deleted == nil && v.Result != nil
}

// viewFor is what someone gets to know about a video, nil for nothing.
func (v Video) viewFor(p Person) *Video {
	if !v.seenBy(p) {
		return nil
	}
	if p.Guest {
		return v.outside()
	}
	if !v.manages(p) {
		v.Share = nil // whoever has it can hand it on
	}
	return &v
}

// outside is what people without an account get to know: nothing about who, when it was filmed or what the file was
// called.
func (v Video) outside() *Video {
	return &Video{ID: v.ID, Title: v.Title, Description: v.Description, Added: v.Added, Status: Ready, Picture: v.Picture,
		Source: v.Source, Result: v.Result, Plan: v.Plan, Took: v.Took, Streams: v.Streams.finished()}
}

func (s *Streams) finished() *Streams {
	if s == nil || s.Status != Ready {
		return nil
	}
	return s
}

// watchable finds a video that p may watch.
func (s *Server) watchable(r *http.Request, p Person) (Video, error) {
	v, ok := s.lib.Get(r.PathValue("id"))
	if !ok || !v.seenBy(p) {
		return Video{}, errNotFound
	}
	return v, nil
}

var tokenRe = regexp.MustCompile(`^[a-z0-9]{26}$`)

func (s *Server) share(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.mine(r, p)
	if err != nil {
		return err
	}
	v, err = s.lib.Change(v.ID, func(v *Video) error {
		if v.Deleted != nil {
			return errors.New("take it out of the trash first")
		}
		if v.Share == nil { // a second press gives the same link
			v.Share = &Share{Token: strings.ToLower(rand.Text()), Made: time.Now(), By: p.Name}
		}
		return nil
	})
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, v)
	return nil
}

func (s *Server) unshare(id string) (Video, error) {
	return s.lib.Change(id, func(v *Video) error { v.Share = nil; return nil })
}

// Shared finds the video of a link.
func (l *Library) Shared(token string) (Video, bool) {
	if !tokenRe.MatchString(token) {
		return Video{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, v := range l.videos {
		if v.Share != nil && v.Share.Token == token && v.Deleted == nil {
			return l.view(v), true
		}
	}
	return Video{}, false
}

type sharedHandler func(w http.ResponseWriter, r *http.Request, v Video) error

// shared handles what's under a share link. It needs no account: the link is the key.
func (s *Server) shared(h sharedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		v, ok := s.lib.Shared(r.PathValue("token"))
		err := errors.New("this link doesn't work any more")
		if ok {
			err = h(w, r, v)
		}
		if err != nil {
			reply(w, http.StatusNotFound, map[string]string{"error": sentence(err)})
		}
	}
}

func (s *Server) sharing(mux *http.ServeMux) {
	// The page comes for any link, and says itself when it doesn't work.
	mux.HandleFunc("GET /s/{token}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		s.asset(w, r, "web/share.html")
	})
	// What the page needs, where people without an account can get it.
	mux.HandleFunc("GET /open/{file...}", func(w http.ResponseWriter, r *http.Request) { s.asset(w, r, "web/"+r.PathValue("file")) })
	mux.HandleFunc("GET /s/{token}/info", s.shared(func(w http.ResponseWriter, _ *http.Request, v Video) error {
		reply(w, http.StatusOK, v.outside())
		return nil
	}))
	mux.HandleFunc("GET /s/{token}/video.mp4", s.shared(func(w http.ResponseWriter, r *http.Request, v Video) error {
		w.Header().Set("Cache-Control", "private, no-cache") // asked again each time, so it stops when the link does
		return s.file(w, r, v.ID, "video.mp4", "video/mp4")
	}))
	mux.HandleFunc("GET /s/{token}/picture.jpg", s.shared(func(w http.ResponseWriter, r *http.Request, v Video) error {
		w.Header().Set("Cache-Control", "private, no-cache")
		return s.file(w, r, v.ID, "picture.jpg", "image/jpeg")
	}))
	mux.HandleFunc("GET /s/{token}/hls/{version}/{file}", s.shared(func(w http.ResponseWriter, r *http.Request, v Video) error {
		return s.streamFile(w, r, v, "private, no-cache")
	}))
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
	w.Header().Set("Cache-Control", cache)
	return s.file(w, r, v.ID, filepath.Join("hls", name), kind)
}
