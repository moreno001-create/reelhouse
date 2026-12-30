package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed web
var web embed.FS

// Person is who is asking: Homeport's sign-in says so in headers (and removes any the browser sends itself).
type Person struct {
	Name  string `json:"name"`
	Shown string `json:"shown"`
	Admin bool   `json:"admin"`
}

type Server struct {
	lib *Library
	dev string // for trying it without Homeport: "name" or "name:admins"
}

func (s *Server) person(r *http.Request) (Person, bool) {
	name, groups, shown := r.Header.Get("Remote-User"), r.Header.Get("Remote-Groups"), r.Header.Get("Remote-Name")
	if name == "" && s.dev != "" {
		name, groups, _ = strings.Cut(s.dev, ":")
	}
	if shown == "" {
		shown = name
	}
	return Person{Name: name, Shown: shown, Admin: slices.Contains(strings.Split(groups, ","), "admins")}, name != ""
}

type handler func(w http.ResponseWriter, r *http.Request, p Person) error

// problem is an error with an HTTP status.
type problem struct {
	code int
	text string
}

func (p problem) Error() string { return p.text }

func (s *Server) handle(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.person(r)
		if !ok {
			reply(w, http.StatusUnauthorized, map[string]string{"error": "Open Reelhouse at its Homeport address, and sign in there."})
			return
		}
		// Another site's page can't add this header, so it can't change anything here in someone's name.
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Reelhouse") != "1" {
			reply(w, http.StatusForbidden, map[string]string{"error": "missing X-Reelhouse header"})
			return
		}
		if err := h(w, r, p); err != nil {
			code := http.StatusBadRequest
			var pr problem
			switch {
			case errors.As(err, &pr):
				code = pr.code
			case errors.Is(err, errNotFound):
				code = http.StatusNotFound
			}
			reply(w, code, map[string]string{"error": sentence(err)})
		}
	}
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func read(w http.ResponseWriter, r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v); err != nil {
		return errors.New("that request can't be read")
	}
	return nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	on := func(pattern string, h handler) { mux.HandleFunc(pattern, s.handle(h)) }
	on("GET /api/all", s.all)
	on("GET /api/events", func(w http.ResponseWriter, r *http.Request, _ Person) error { s.lib.events.ServeHTTP(w, r); return nil })
	on("POST /api/uploads", s.startUpload)
	on("GET /api/uploads/{id}", s.uploadState)
	on("PUT /api/uploads/{id}", s.piece)
	on("DELETE /api/uploads/{id}", s.cancelUpload)
	on("PATCH /api/videos/{id}", s.edit)
	on("POST /api/videos/{id}/trash", s.changeOne(func(id string) (Video, error) { return s.lib.Trash(id, true) }))
	on("POST /api/videos/{id}/restore", s.changeOne(func(id string) (Video, error) { return s.lib.Trash(id, false) }))
	on("DELETE /api/videos/{id}", s.erase)
	on("POST /api/videos/{id}/stop", s.changeOne(s.stop))
	on("POST /api/videos/{id}/convert", s.convertAgain)
	on("DELETE /api/videos/{id}/source", s.changeOne(s.dropSource))
	on("POST /api/videos/{id}/picture", s.setPicture)
	on("GET /media/{id}/video.mp4", s.video)
	on("GET /media/{id}/source", s.source)
	on("GET /media/{id}/picture.jpg", s.pictureFile)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("GET /", s.page)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}

var pageTags = map[string]string{}

func init() {
	_ = fs.WalkDir(web, "web", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := web.ReadFile(p)
			sum := sha256.Sum256(b)
			pageTags[p] = `"` + hex.EncodeToString(sum[:8]) + `"`
		}
		return nil
	})
}

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	p := path.Join("web", path.Clean("/"+r.URL.Path))
	if r.URL.Path == "/" {
		p = "web/index.html"
	}
	b, err := web.ReadFile(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", pageTags[p])
	w.Header().Set("Content-Type", mime.TypeByExtension(filepath.Ext(p)))
	if r.Header.Get("If-None-Match") == pageTags[p] {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(b)
}

func (s *Server) all(w http.ResponseWriter, _ *http.Request, p Person) error {
	reply(w, http.StatusOK, map[string]any{"me": p, "videos": s.lib.List(), "uploads": s.lib.UploadsOf(p.Name),
		"free": freeSpace(s.lib.dir), "total": totalSpace(s.lib.dir), "trashDays": trashDays})
	return nil
}

var sizesAllowed = []int{0, 1440, 1080, 720, 480}

func (s *Server) startUpload(w http.ResponseWriter, r *http.Request, p Person) error {
	var in Upload
	if err := read(w, r, &in); err != nil {
		return err
	}
	if !slices.Contains(sizesAllowed, in.MaxShort) {
		return errors.New("choose one of the listed sizes")
	}
	u := &Upload{Name: clip(in.Name, 250), Size: in.Size, Modified: in.Modified, Title: clip(in.Title, 200), MaxShort: in.MaxShort, KeepSource: in.KeepSource,
		Owner: p.Name, OwnerName: p.Shown}
	if err := s.lib.StartUpload(u); err != nil {
		return err
	}
	reply(w, http.StatusCreated, map[string]any{"id": u.ID, "got": 0})
	return nil
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func (s *Server) myUpload(r *http.Request, p Person) (*Upload, error) {
	u := s.lib.Upload(r.PathValue("id"))
	if u == nil || u.Owner != p.Name {
		return nil, problem{http.StatusNotFound, "that upload isn't here any more"}
	}
	return u, nil
}

// uploadState says how much of an upload is there, so it goes on from there. One that is all there is a video.
func (s *Server) uploadState(w http.ResponseWriter, r *http.Request, p Person) error {
	if v, ok := s.lib.Get(r.PathValue("id")); ok && v.Owner == p.Name {
		reply(w, http.StatusOK, map[string]any{"done": true})
		return nil
	}
	u, err := s.myUpload(r, p)
	if err != nil {
		return err
	}
	u.busy.Lock() // a piece still being written counts once it's in
	got := u.Got
	u.busy.Unlock()
	reply(w, http.StatusOK, map[string]any{"got": got, "size": u.Size})
	return nil
}

func (s *Server) piece(w http.ResponseWriter, r *http.Request, p Person) error {
	u, err := s.myUpload(r, p)
	if err != nil {
		return err
	}
	offset, err := strconv.ParseInt(r.URL.Query().Get("at"), 10, 64)
	if err != nil {
		return errors.New("say where the piece goes")
	}
	// A connection that went silent mustn't hold the upload forever.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Minute))
	got, done, err := s.lib.Piece(u, offset, r.Body)
	if errors.Is(err, errOffset) {
		reply(w, http.StatusConflict, map[string]any{"got": got, "error": sentence(err)})
		return nil
	}
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{"got": got, "done": done})
	return nil
}

func (s *Server) cancelUpload(w http.ResponseWriter, r *http.Request, p Person) error {
	u, err := s.myUpload(r, p)
	if err != nil {
		return err
	}
	s.lib.CancelUpload(u)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// mine finds a video that p may change: their own, or any for an admin.
func (s *Server) mine(r *http.Request, p Person) (Video, error) {
	v, ok := s.lib.Get(r.PathValue("id"))
	if !ok {
		return v, errNotFound
	}
	if v.Owner != p.Name && !p.Admin {
		return v, problem{http.StatusForbidden, "only " + v.OwnerName + " or an admin can change this video"}
	}
	return v, nil
}

func (s *Server) changeOne(f func(id string) (Video, error)) handler {
	return func(w http.ResponseWriter, r *http.Request, p Person) error {
		v, err := s.mine(r, p)
		if err != nil {
			return err
		}
		if v, err = f(v.ID); err != nil {
			return err
		}
		reply(w, http.StatusOK, v)
		return nil
	}
}

func (s *Server) edit(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.mine(r, p)
	if err != nil {
		return err
	}
	var in struct{ Title, Description *string }
	if err := read(w, r, &in); err != nil {
		return err
	}
	v, err = s.lib.Change(v.ID, func(v *Video) error {
		if in.Title != nil {
			t := strings.TrimSpace(clip(*in.Title, 200))
			if t == "" {
				return errors.New("give it a title")
			}
			v.Title = t
		}
		if in.Description != nil {
			v.Description = strings.TrimSpace(clip(*in.Description, 5000))
		}
		return nil
	})
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, v)
	return nil
}

func (s *Server) erase(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.mine(r, p)
	if err != nil {
		return err
	}
	if v.Deleted == nil {
		return errors.New("move it to the trash first")
	}
	if err := s.lib.Erase(v.ID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) stop(id string) (Video, error) {
	return s.lib.Change(id, func(v *Video) error {
		switch v.Status {
		case Queued:
			s.lib.unqueue(id)
			v.Status, v.Error = Failed, "Converting was stopped."
			if v.Result != nil {
				v.Status, v.Error = Ready, ""
			}
		case Converting:
			s.lib.unqueue(id) // the conversion itself says it was stopped
		default:
			return errors.New("it isn't being converted")
		}
		return nil
	})
}

func (s *Server) convertAgain(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.mine(r, p)
	if err != nil {
		return err
	}
	in := struct{ MaxShort int }{v.MaxShort}
	if r.ContentLength != 0 {
		if err := read(w, r, &in); err != nil {
			return err
		}
	}
	if !slices.Contains(sizesAllowed, in.MaxShort) {
		return errors.New("choose one of the listed sizes")
	}
	v, err = s.lib.Change(v.ID, func(v *Video) error {
		switch {
		case v.Deleted != nil:
			return errors.New("take it out of the trash first")
		case !v.HasSource:
			return errors.New("the uploaded file wasn't kept, so there's nothing to convert again")
		case v.Status != Ready && v.Status != Failed:
			return errors.New("it's already waiting or being converted")
		}
		v.MaxShort, v.Status, v.Error = in.MaxShort, Checking, ""
		go s.lib.check(v.ID) // works out again what to do with it, then queues it
		return nil
	})
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, v)
	return nil
}

func (s *Server) dropSource(id string) (Video, error) {
	return s.lib.Change(id, func(v *Video) error {
		if v.Status != Ready || v.Result == nil {
			return errors.New("the uploaded file is needed until the video is ready")
		}
		if err := os.Remove(s.lib.path(id, "source")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		v.HasSource, v.KeepSource = false, false
		return nil
	})
}

func (s *Server) setPicture(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.mine(r, p)
	if err != nil {
		return err
	}
	var in struct{ At float64 }
	if err := read(w, r, &in); err != nil {
		return err
	}
	if v.Result == nil || in.At < 0 || in.At > v.Result.Duration+1 {
		return errors.New("choose a moment in the video")
	}
	if err := picture(r.Context(), &Info{}, s.lib.path(v.ID, "video.mp4"), s.lib.path(v.ID, "picture.jpg"), min(in.At, max(0, v.Result.Duration-0.1))); err != nil {
		return err
	}
	v, err = s.lib.Change(v.ID, func(v *Video) error { v.Picture++; v.OwnPicture = true; return nil })
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, v)
	return nil
}

func (s *Server) file(w http.ResponseWriter, r *http.Request, id, name, kind string) error {
	f, err := os.Open(s.lib.path(id, name))
	if err != nil {
		return errNotFound
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", kind)
	http.ServeContent(w, r, "", fi.ModTime(), f)
	return nil
}

func attach(w http.ResponseWriter, name string) {
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": strings.Map(func(c rune) rune {
		if c < 32 || strings.ContainsRune(`/\:*?"<>|`, c) {
			return '-'
		}
		return c
	}, name)}))
}

func (s *Server) video(w http.ResponseWriter, r *http.Request, _ Person) error {
	v, ok := s.lib.Get(r.PathValue("id"))
	if !ok || v.Result == nil {
		return errNotFound
	}
	if r.URL.Query().Has("download") {
		attach(w, v.Title+".mp4")
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	return s.file(w, r, v.ID, "video.mp4", "video/mp4")
}

// source is the uploaded file, for whoever may change the video (it can say where it was filmed). Only as a download.
func (s *Server) source(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.mine(r, p)
	if err != nil {
		return err
	}
	if !v.HasSource {
		return errNotFound
	}
	attach(w, v.File)
	w.Header().Set("Cache-Control", "private, no-cache")
	return s.file(w, r, v.ID, "source", "application/octet-stream")
}

func (s *Server) pictureFile(w http.ResponseWriter, r *http.Request, _ Person) error {
	v, ok := s.lib.Get(r.PathValue("id"))
	if !ok {
		return errNotFound
	}
	w.Header().Set("Cache-Control", "private, max-age=31536000") // its address changes when it does
	return s.file(w, r, v.ID, "picture.jpg", "image/jpeg")
}
