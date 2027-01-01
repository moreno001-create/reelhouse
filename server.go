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
	// Guest is anyone without an account. Public says the site is open to them.
	Guest  bool `json:"guest"`
	Public bool `json:"public"`
	Kid    bool `json:"kid"`  // only sees what's marked for kids
	Open   bool `json:"open"` // has the hidden section open

	pass string // the one that opened it
}

type Server struct {
	lib *Library
	dev string // for trying it without Homeport: "name" or "name:admins"
}

func (s *Server) person(r *http.Request) Person {
	name, groups, shown := r.Header.Get("Remote-User"), r.Header.Get("Remote-Groups"), r.Header.Get("Remote-Name")
	if name == "" && s.dev != "" {
		name, groups, _ = strings.Cut(s.dev, ":")
	}
	if shown == "" {
		shown = name
	}
	p := Person{Name: name, Shown: shown, Guest: name == "", Public: r.Header.Get("Remote-Access") == "public"}
	p.Admin = !p.Guest && slices.Contains(strings.Split(groups, ","), "admins")
	p.Kid = !p.Guest && !p.Admin && s.lib.isKid(name)
	if c, err := r.Cookie(hiddenCookie); err == nil && !p.Guest && !p.Kid {
		// A page that's only open, and connects again by itself, doesn't count as using it.
		used := r.URL.Path != "/api/all" && r.URL.Path != "/api/events"
		if s.lib.passWorks(c.Value, name, used) {
			p.Open, p.pass = true, c.Value
		}
	}
	return p
}

type handler func(w http.ResponseWriter, r *http.Request, p Person) error

// problem is an error with an HTTP status.
type problem struct {
	code int
	text string
}

func (p problem) Error() string { return p.text }

// handle handles what needs an account; with open, guests may ask too when the site is open to anyone, and h gives them
// only what they may see.
func (s *Server) handle(h handler, open bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := s.person(r)
		if p.Guest && !(open && p.Public) {
			reply(w, http.StatusUnauthorized, map[string]string{"error": "Sign in with your Homeport account first."})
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

// readBig is for lists of files and subtitles.
func readBig(w http.ResponseWriter, r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(v); err != nil {
		return errors.New("that request can't be read, or it's too large")
	}
	return nil
}

// change changes a video and answers with it, as p may see it.
func (s *Server) change(w http.ResponseWriter, p Person, id string, f func(v *Video) error) error {
	v, err := s.lib.Change(id, f)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, v.viewFor(p))
	return nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	on := func(pattern string, h handler) { mux.HandleFunc(pattern, s.handle(h, false)) }
	open := func(pattern string, h handler) { mux.HandleFunc(pattern, s.handle(h, true)) }
	open("GET /api/all", s.all)
	open("GET /api/events", func(w http.ResponseWriter, r *http.Request, p Person) error {
		s.lib.events.Serve(w, r, p, func() bool { q := s.person(r); return q.Open == p.Open && q.Kid == p.Kid })
		return nil
	})
	open("GET /media/{id}/hls/{version}/{file}", s.stream)
	open("GET /media/{id}/video.mp4", s.video)
	open("GET /media/{id}/original.mp4", s.originalFile)
	open("GET /media/{id}/picture.jpg", s.pictureFile)
	open("GET /media/{id}/preview.jpg", s.watchFile("preview.jpg", "image/jpeg"))
	open("GET /media/{id}/subtitles.vtt", s.watchFile("subtitles.vtt", "text/vtt; charset=utf-8"))
	open("GET /api/search", s.search)
	s.sharing(mux)
	on("PUT /api/videos/{id}/place", s.place)
	on("DELETE /api/videos/{id}/place", s.place)
	on("POST /api/videos/{id}/comments", s.comment)
	on("DELETE /api/videos/{id}/comments/{comment}", s.uncomment)
	on("POST /api/videos/{id}/heart", s.heart)
	on("DELETE /api/videos/{id}/heart", s.heart)
	on("POST /api/videos/{id}/trim", s.trim)
	on("POST /api/videos/{id}/subtitles", s.makeSubtitles)
	on("PUT /api/videos/{id}/subtitles", s.ownSubtitles)
	on("DELETE /api/videos/{id}/subtitles", s.changeOne(s.removeSubtitles))
	on("POST /api/albums", s.makeAlbum)
	on("PATCH /api/albums/{id}", s.editAlbum)
	on("DELETE /api/albums/{id}", s.removeAlbum)
	on("POST /api/albums/{id}/videos", s.addToAlbum)
	on("DELETE /api/albums/{id}/videos/{video}", s.takeFromAlbum)
	on("POST /api/albums/{id}/share", s.shareAlbum)
	on("DELETE /api/albums/{id}/share", s.unshareAlbum)
	on("PUT /api/videos/{id}/chapters", s.chapters)
	on("PUT /api/videos/{id}/intro", s.setIntro)
	on("POST /api/videos/{id}/subtitles/{lang}", s.translate)
	on("DELETE /api/videos/{id}/subtitles/{lang}", s.translate)
	open("GET /media/{id}/words/{lang}", func(w http.ResponseWriter, r *http.Request, p Person) error {
		v, err := s.watchable(r, p)
		if err != nil {
			return err
		}
		return s.words(w, r, v, v.cached("private, max-age=86400"))
	})
	on("POST /api/highlights", s.join)
	on("GET /api/space", s.space)
	on("POST /api/known", s.known)
	open("GET /media/{id}/small/{file}", s.smallFile)
	on("POST /api/videos/{id}/tv", s.forTV)
	on("POST /api/videos/{id}/together", s.startRoom)
	on("GET /api/rooms/{id}/events", s.roomEvents)
	on("POST /api/rooms/{id}/state", s.roomSet)
	on("POST /api/rooms/{id}/say", s.roomSay)
	on("POST /api/hidden/open", s.openHidden)
	on("POST /api/hidden/lock", s.lockHidden)
	on("PUT /api/hidden", s.setHidden)
	on("PUT /api/kids", s.setKids)
	on("POST /api/news/seen", s.newsSeen)
	on("PUT /api/news/quiet", s.newsQuiet)
	on("POST /api/news/device", s.addDevice)
	on("DELETE /api/news/device", s.dropDevice)
	// A phone's share menu posts here. The page's own worker takes it before it's sent; without one yet, the page opens.
	mux.HandleFunc("POST /share-target", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/#/shared", http.StatusSeeOther) })
	on("GET /api/import", s.importList)
	on("POST /api/import", s.importFiles)
	on("POST /api/videos/{id}/share", s.share)
	on("DELETE /api/videos/{id}/share", s.changeOne(s.unshare))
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
	on("DELETE /api/videos/{id}/original", s.changeOne(s.dropOriginal))
	on("DELETE /api/videos/{id}/source", s.changeOne(s.dropSource))
	on("POST /api/videos/{id}/picture", s.setPicture)
	on("POST /api/videos/{id}/streams", s.changeOne(s.makeQualities))
	on("DELETE /api/videos/{id}/streams", s.changeOne(s.removeQualities))
	on("PUT /api/sizes", s.setSizes)
	on("POST /api/live", s.goLive)
	on("GET /api/obs", s.getOBS)
	on("PUT /api/obs", s.setOBS)
	on("DELETE /api/obs", s.dropOBS)
	on("PUT /api/live/{id}/{n}", s.livePiece)
	on("DELETE /api/live/{id}", s.stopLive)
	open("GET /live/{id}/{file}", s.liveFile)
	on("GET /media/{id}/source", s.source)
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
	s.asset(w, r, p)
}

func (s *Server) asset(w http.ResponseWriter, r *http.Request, p string) {
	b, err := web.ReadFile(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", pageTags[p])
	kind := mime.TypeByExtension(filepath.Ext(p))
	if strings.HasSuffix(p, ".webmanifest") {
		kind = "application/manifest+json"
	}
	w.Header().Set("Content-Type", kind)
	if r.Header.Get("If-None-Match") == pageTags[p] {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(b)
}

func (s *Server) all(w http.ResponseWriter, _ *http.Request, p Person) error {
	videos := []*Video{}
	for _, v := range s.lib.List() {
		if x := v.viewFor(p); x != nil {
			videos = append(videos, x)
		}
	}
	albums := s.lib.albumsFor(p)
	if p.Guest {
		reply(w, http.StatusOK, map[string]any{"me": p, "videos": videos, "albums": albums, "lives": s.lib.livesFor(p), "trashDays": trashDays})
		return nil
	}
	s.lib.mu.Lock()
	m := s.lib.member(p)
	if m.OBS != nil && time.Since(m.OBS.Seen) > 24*time.Hour {
		m.OBS.Seen = time.Now()
		s.lib.savePeople()
	}
	places, people, news, quiet, rooms := s.lib.placesFor(m, p), s.lib.everyone(), slices.Clone(m.News), slices.Clone(m.Quiet), s.lib.roomsFor(p)
	s.lib.mu.Unlock()
	reply(w, http.StatusOK, map[string]any{"me": p, "videos": videos, "albums": albums, "places": places, "people": people, "news": news, "quiet": quiet, "rooms": rooms, "lives": s.lib.livesFor(p), "hidden": s.lib.hiddenFor(p), "kids": s.lib.kidsFor(p), "obs": s.lib.obsAddress != "", "one": s.lib.oneSize(nil), "pushKey": s.lib.pushPublic(), "subtitles": s.lib.whisper != "", "translate": s.lib.canTranslate(), "uploads": s.lib.UploadsOf(p),
		"free": freeSpace(s.lib.dir), "total": totalSpace(s.lib.dir), "trashDays": trashDays})
	return nil
}

var sizesAllowed = []int{0, 1440, 1080, 720, 480}

var errNobody = errors.New("choose who can watch it")

func (s *Server) startUpload(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct {
		Upload
		One *bool `json:"one"` // not said: as the site does
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	if !slices.Contains(sizesAllowed, in.MaxShort) {
		return errors.New("choose one of the listed sizes")
	}
	u := &Upload{Name: clip(in.Name, 250), Size: in.Size, Modified: in.Modified, Title: clip(in.Title, 200), MaxShort: in.MaxShort, One: s.lib.oneSize(in.One), KeepSource: in.KeepSource, KeepOriginal: in.KeepOriginal, Private: in.Private, Hidden: in.Hidden,
		Owner: p.Name, OwnerName: p.Shown, Album: in.Album, admin: p.Admin}
	s.lib.mu.Lock()
	u.Only = s.lib.known(in.Only)
	s.lib.mu.Unlock()
	if len(in.Only) > 0 && len(u.Only) == 0 {
		return errNobody
	}
	if u.Hidden {
		if !p.Open {
			return errLocked
		}
		u.Album = ""
	}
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
	if !ok || !v.seenBy(p) {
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
		reply(w, http.StatusOK, v.viewFor(p))
		return nil
	}
}

func (s *Server) edit(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.mine(r, p)
	if err != nil {
		return err
	}
	var in struct {
		Title, Description *string
		Private            *bool
		Only               *[]string
		Kids, Hidden       *bool
		Show               *Episode
		Guess              bool // go by its name again
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	if in.Kids != nil && !p.Admin {
		return problem{http.StatusForbidden, "only admins can choose what's for kids"}
	}
	if in.Hidden != nil {
		if may, set := s.lib.mayHide(p); !may || !set {
			return errLocked
		}
	}
	return s.change(w, p, v.ID, func(v *Video) error {
		if in.Hidden != nil && *in.Hidden != v.Hidden {
			if *in.Hidden {
				s.lib.hide(v)
			} else {
				v.Hidden = false
			}
		}
		if in.Kids != nil && !v.Hidden {
			v.Kids = *in.Kids
		}
		if in.Guess || in.Show != nil || in.Title != nil && *in.Title != v.Title {
			v.Heard = "" // among other episodes now, perhaps
		}
		if in.Guess {
			v.Show = nil
		} else if in.Show != nil {
			if err := in.Show.check(); err != nil {
				return err
			}
			v.Show = in.Show
		}
		if in.Title != nil {
			t := strings.TrimSpace(clip(*in.Title, 200))
			if t == "" {
				return errors.New("give it a title")
			}
			v.Title = t
		}
		if in.Private != nil {
			v.Private = *in.Private
		}
		if in.Only != nil {
			only := s.lib.known(*in.Only)
			if len(*in.Only) > 0 && len(only) == 0 {
				return errNobody
			}
			v.Only = only
		}
		if in.Description != nil {
			v.Description = strings.TrimSpace(clip(*in.Description, 5000))
		}
		return nil
	})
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
			s.lib.queue = slices.DeleteFunc(s.lib.queue, func(x string) bool { return x == id })
			v.Status, v.Error = Failed, "Converting was stopped."
			if v.Result != nil {
				v.Status, v.Error, v.Trim = Ready, "", v.Trimmed
			}
		case Converting:
			if stop := s.lib.stopping[id]; stop != nil {
				stop()
			}
			// the conversion itself says it was stopped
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
	in := struct {
		MaxShort     int
		KeepOriginal *bool
	}{MaxShort: v.MaxShort}
	if r.ContentLength != 0 {
		if err := read(w, r, &in); err != nil {
			return err
		}
	}
	if !slices.Contains(sizesAllowed, in.MaxShort) {
		return errors.New("choose one of the listed sizes")
	}
	return s.change(w, p, v.ID, func(v *Video) error {
		switch {
		case v.Deleted != nil:
			return errors.New("take it out of the trash first")
		case !v.HasSource && len(v.Clips) > 0 && v.Status == Failed: // highlights are joined again
			s.lib.enqueue(v)
			return nil
		case !v.HasSource && v.Original == nil:
			return errors.New("the uploaded file wasn't kept, so there's nothing to convert again")
		case v.Status != Ready && v.Status != Failed:
			return errors.New("it's already waiting or being converted")
		}
		if !v.HasSource { // the original quality is as good
			if err := os.Link(s.lib.path(v.ID, "original.mp4"), s.lib.path(v.ID, "source")); err != nil {
				return errors.New("the drive can't use the original quality for this")
			}
			v.HasSource, v.File = true, strings.TrimSuffix(v.File, filepath.Ext(v.File))+".mp4"
		}
		if in.KeepOriginal != nil {
			v.KeepOriginal = *in.KeepOriginal
		}
		v.MaxShort, v.Status, v.Error = in.MaxShort, Checking, ""
		go s.lib.check(v.ID) // works out again what to do with it, then queues it
		return nil
	})
}

// trim keeps only a part of a video, given in seconds of how it is now; from 0 to 0 brings back the whole. The whole is
// kept as the uploaded file, so it can be undone until someone deletes that.
func (s *Server) trim(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.mine(r, p)
	if err != nil {
		return err
	}
	var in Trim
	if err := read(w, r, &in); err != nil {
		return err
	}
	return s.change(w, p, v.ID, func(v *Video) error {
		if v.Status != Ready || v.Result == nil || v.Deleted != nil {
			return errors.New("the video has to be ready first")
		}
		if in.From == 0 && in.To == 0 {
			if v.Trimmed == nil {
				return errors.New("it isn't trimmed")
			}
			v.Trim = nil
		} else {
			in.To = min(in.To, v.Result.Duration)
			if in.From < 0 || in.To-in.From < 1 {
				return errors.New("keep at least a second")
			}
			if in.From < 0.05 && in.To > v.Result.Duration-0.05 {
				return errors.New("move the start or the end first")
			}
			if v.Trimmed != nil {
				in.From, in.To = in.From+v.Trimmed.From, in.To+v.Trimmed.From
			}
			if !v.HasSource {
				best := "video.mp4"
				if v.Original != nil {
					best = "original.mp4"
				}
				if err := os.Link(s.lib.path(v.ID, best), s.lib.path(v.ID, "source")); err != nil {
					return errors.New("the drive can't keep the whole video next to the trimmed one")
				}
				v.File = strings.TrimSuffix(v.File, filepath.Ext(v.File)) + ".mp4"
			}
			v.HasSource, v.KeepSource, v.Trim = true, true, &Trim{in.From, in.To}
		}
		v.Status, v.Error = Checking, ""
		go s.lib.check(v.ID)
		return nil
	})
}

func (s *Server) dropSource(id string) (Video, error) {
	return s.lib.Change(id, func(v *Video) error {
		if v.Status != Ready || v.Result == nil {
			return errors.New("the uploaded file is needed until the video is ready")
		}
		if err := os.Remove(s.lib.path(id, "source")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		v.HasSource, v.KeepSource, v.Trim, v.Trimmed = false, false, nil, nil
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
	return s.change(w, p, v.ID, func(v *Video) error { v.Picture++; v.OwnPicture = true; return nil })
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

func (s *Server) video(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.watchable(r, p)
	if err != nil || v.Result == nil {
		return errNotFound
	}
	if r.URL.Query().Has("download") {
		attach(w, v.Title+".mp4")
	}
	w.Header().Set("Cache-Control", v.cached("private, no-cache"))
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
	w.Header().Set("Cache-Control", v.cached("private, no-cache"))
	return s.file(w, r, v.ID, "source", "application/octet-stream")
}

func (s *Server) pictureFile(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.watchable(r, p)
	if err != nil {
		return errNotFound
	}
	w.Header().Set("Cache-Control", v.cached("private, max-age=31536000")) // its address changes when it does
	return s.file(w, r, v.ID, "picture.jpg", "image/jpeg")
}

// watchFile is one of a video's files that comes with it; its address changes when it does.
func (s *Server) watchFile(name, kind string) handler {
	return func(w http.ResponseWriter, r *http.Request, p Person) error {
		v, err := s.watchable(r, p)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", v.cached("private, max-age=86400"))
		return s.file(w, r, v.ID, name, kind)
	}
}
