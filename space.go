package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ---- what takes the space

type spaceOf struct {
	ID       string `json:"id"`
	Plays    int64  `json:"plays"`   // video.mp4
	Source   int64  `json:"source"`  // the uploaded file
	Streams  int64  `json:"streams"` // the other qualities
	Original int64  `json:"original"`
	Rest     int64  `json:"rest"` // pictures, subtitles, what's being made
}

func dirSize(dir string) (n int64) {
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// space says what takes room: of someone's own videos, and for admins of everyone's.
func (s *Server) space(w http.ResponseWriter, _ *http.Request, p Person) error {
	l, out := s.lib, []spaceOf{}
	for _, v := range l.List() {
		if !v.manages(p) || !v.seenBy(p) {
			continue
		}
		x := spaceOf{ID: v.ID}
		size := func(name string) int64 {
			fi, err := os.Stat(l.path(v.ID, name))
			if err != nil {
				return 0
			}
			return fi.Size()
		}
		x.Plays, x.Source, x.Streams, x.Original = size("video.mp4"), size("source"), dirSize(l.path(v.ID, "hls")), size("original.mp4")
		x.Rest = max(0, dirSize(filepath.Join(l.dir, "videos", v.ID))-x.Plays-x.Source-x.Streams-x.Original)
		out = append(out, x)
	}
	all := map[string]any{"videos": out, "free": freeSpace(l.dir), "total": totalSpace(l.dir), "kept": l.minFree}
	if p.Admin {
		all["uploads"], all["import"], all["models"] = dirSize(filepath.Join(l.dir, "uploads")), dirSize(filepath.Join(l.dir, "import")), dirSize(filepath.Join(l.dir, "models"))
	}
	reply(w, http.StatusOK, all)
	return nil
}

// ---- the same file twice

const printPart = 1 << 20

// fingerprint tells files apart by their size and their first and last megabyte: the page works out the same before it
// uploads, without reading all of a large file.
func fingerprint(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	h := sha256.New()
	fmt.Fprintf(h, "%d\n", fi.Size())
	if _, err := io.Copy(h, io.NewSectionReader(f, 0, printPart)); err != nil {
		return ""
	}
	if _, err := io.Copy(h, io.NewSectionReader(f, max(0, fi.Size()-printPart), printPart)); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// twin finds a video made from the same file that p may see: by its fingerprint, or for older videos by name and size.
// One that can be watched, or soon, comes before one in the trash or that couldn't be converted; else the one that was
// here first (called with the lock held).
func (l *Library) twin(p Person, name string, size int64, print string) *Video {
	var best *Video
	for _, v := range l.videos {
		if !v.seenBy(p) {
			continue
		}
		same := v.Source != nil && v.Source.Size == size && v.File == name
		if v.Print != "" && print != "" {
			same = v.Print == print
		}
		if same && (best == nil || v.here() && !best.here() || v.here() == best.here() && v.Added.Before(best.Added)) {
			best = v
		}
	}
	return best
}

// here says whether adding its file again would be for nothing.
func (v *Video) here() bool { return v.Deleted == nil && v.Status != Failed }

// double is what makes adding a file again needless: a video, or someone's own upload that's still coming in
// (called with the lock held).
func (l *Library) double(p Person, name string, size int64, print string) *Twin {
	if v := l.twin(p, name, size, print); v != nil && v.here() {
		return &Twin{ID: v.ID, Title: v.Title}
	}
	for _, u := range l.uploads {
		if print != "" && u.Print == print && u.Owner == p.Name && (!u.Hidden || p.Open) {
			return &Twin{Title: u.Title}
		}
	}
	return nil
}

// Twin is what a skipped file is the same as. An upload has no id here.
type Twin struct {
	ID    string `json:"id,omitempty"`
	Title string `json:"title"`
}

func (s *Server) known(w http.ResponseWriter, r *http.Request, p Person) error {
	var in struct {
		Files []struct {
			Name  string
			Size  int64
			Print string
		}
	}
	if err := readBig(w, r, &in); err != nil {
		return err
	}
	l, out := s.lib, make([]string, len(in.Files))
	l.mu.Lock()
	for i, f := range in.Files {
		if v := l.twin(p, f.Name, f.Size, f.Print); v != nil {
			out[i] = v.ID
		}
	}
	l.mu.Unlock()
	reply(w, http.StatusOK, out)
	return nil
}

// ---- smaller files, for downloading and for TVs

var smallRe = regexp.MustCompile(`^(\d)\.mp4$`)

// small gives the path of one of a video's qualities as an ordinary file. It's put together from the streaming one, with
// nothing converted, and kept for a day.
func (l *Library) small(ctx context.Context, v Video, n int) (string, error) {
	if v.Streams == nil || v.Streams.Status != Ready || n < 0 || n >= len(v.Streams.Qualities) {
		return "", errNotFound
	}
	path := l.path(v.ID, "small-"+v.Streams.Version+"-"+strconv.Itoa(n)+".mp4")
	l.smallMu.Lock()
	defer l.smallMu.Unlock()
	if _, err := os.Stat(path); err == nil {
		now := time.Now()
		_ = os.Chtimes(path, now, now)
		return path, nil
	}
	if free := freeSpace(l.dir); free < l.minFree+v.Streams.Qualities[n].Size*2 {
		return "", errors.New("there isn't enough room on the drive to make that file")
	}
	part := l.path(v.ID, "small-new.mp4")
	defer os.Remove(part)
	args := append([]string{"-hide_banner", "-nostdin", "-y", "-v", "error"}, inputArgs(l.path(v.ID, filepath.Join("hls", strconv.Itoa(n)+".mp4")))...)
	out, err := exec.CommandContext(ctx, "ffmpeg", append(args, "-map", "0", "-c", "copy", "-movflags", "+faststart", "-f", "mp4", "file:"+part)...).CombinedOutput()
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("%s (%s): no smaller file: %s", v.name(), v.ID, lastLine(string(out), err))
		}
		return "", errors.New("that file couldn't be made")
	}
	return path, os.Rename(part, path)
}

func (l *Library) sweepSmall(now time.Time) {
	files, _ := filepath.Glob(filepath.Join(l.dir, "videos", "*", "small-*.mp4"))
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && now.Sub(fi.ModTime()) > 24*time.Hour {
			_ = os.Remove(f)
		}
	}
}

func (s *Server) smallFile(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.watchable(r, p)
	m := smallRe.FindStringSubmatch(r.PathValue("file"))
	if err != nil || m == nil {
		return errNotFound
	}
	n, _ := strconv.Atoi(m[1])
	path, err := s.lib.small(r.Context(), v, n)
	if err != nil {
		return err
	}
	q := v.Streams.Qualities[n]
	attach(w, fmt.Sprintf("%s (%dp).mp4", v.Title, min(q.Width, q.Height)))
	w.Header().Set("Cache-Control", v.cached("private, no-cache"))
	return s.file(w, r, v.ID, filepath.Base(path), "video/mp4")
}

// ---- on a TV

// tvPass lets a TV fetch one video for a while: it opens the address itself, and can't sign in.
type tvPass struct {
	video, file string
	person      Person
	until       time.Time
}

const tvTime = 12 * time.Hour

func (s *Server) forTV(w http.ResponseWriter, r *http.Request, p Person) error {
	v, err := s.watchable(r, p)
	if err != nil {
		return err
	}
	if v.Result == nil || v.Deleted != nil {
		return errors.New("the video has to be ready first")
	}
	file := "video.mp4"
	if min(v.Result.Width, v.Result.Height) > 1080 && v.Streams != nil && v.Streams.Status == Ready { // many TVs play no larger H.264
		for i, q := range v.Streams.Qualities {
			if min(q.Width, q.Height) <= 1080 {
				path, err := s.lib.small(r.Context(), v, i)
				if err != nil {
					return err
				}
				file = filepath.Base(path)
				break
			}
		}
	}
	l, now, token := s.lib, time.Now(), strings.ToLower(rand.Text())
	l.mu.Lock()
	for k, x := range l.tv {
		if now.After(x.until) {
			delete(l.tv, k)
		}
	}
	l.tv[token] = tvPass{v.ID, file, p, now.Add(tvTime)}
	l.mu.Unlock()
	reply(w, http.StatusOK, map[string]string{"url": "/s/tv/" + token + "/video.mp4"})
	return nil
}

func (s *Server) tvFile(name, kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		w.Header().Set("Cache-Control", "private, no-cache")
		s.lib.mu.Lock()
		x, ok := s.lib.tv[r.PathValue("token")]
		s.lib.mu.Unlock()
		v, there := s.lib.Get(x.video)
		x.person.Open = x.person.Open && s.lib.passWorks(x.person.pass, x.person.Name, true) // locked here is locked there
		if !ok || time.Now().After(x.until) || !there || v.Deleted != nil || !v.seenBy(x.person) {
			http.NotFound(w, r)
			return
		}
		file := name
		if file == "video.mp4" {
			file = x.file
		}
		if s.file(w, r, v.ID, file, kind) != nil {
			http.NotFound(w, r)
		}
	}
}
